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
	emittedHelp   map[string]bool
	visiting      map[string]bool
	typeDecls     strings.Builder
	rcDecls       strings.Builder
	helperDecls   strings.Builder
	eqDecls       strings.Builder
	eqFwdDecls    strings.Builder
	tmpSeq        int
}

func (e *emitter) nextTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("_ct%d", e.tmpSeq)
}

func (e *emitter) emitProgram() (string, error) {
	// 1. Collect and emit all composite type definitions in dependency order.
	for _, st := range e.prog.Structs {
		e.ensureType(&mir.Type{Kind: mir.TyStruct, Name: st.Name})
	}
	for _, en := range e.prog.Enums {
		e.ensureType(&mir.Type{Kind: mir.TyEnum, Name: en.Name})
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
	for _, sd := range e.prog.Statics {
		e.ensureType(sd.Type)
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

	var out strings.Builder
	out.WriteString(runtimeC)

	// Forward declarations for user structs, enums, and dyn trait fat pointers.
	for _, st := range e.prog.Structs {
		fmt.Fprintf(&out, "typedef struct %s %s;\n", st.Name, st.Name)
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
		out.WriteString("};\n")
	}
	out.WriteByte('\n')

	// Typed runtime helpers (Vec, HashMap, etc.) and structural equality helpers.
	out.WriteString(e.helperDecls.String())
	out.WriteString(e.eqFwdDecls.String())
	out.WriteString(e.eqDecls.String())
	out.WriteByte('\n')

	// Extern "C" declarations (use __asm__ symbol alias so declarations never clash
	// with standard C headers like <string.h> or <math.h> regardless of signedness).
	for _, ex := range e.prog.Externs {
		retC := e.cType(ex.Ret)
		if ex.Ret == nil || ex.Ret.Kind == mir.TyUnit {
			retC = "void"
		}
		var ps []string
		for _, pt := range ex.Params {
			ps = append(ps, e.cType(pt))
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
		if sd.HasConstInit {
			fmt.Fprintf(&out, "static %s %s = %s;\n", e.cType(sd.Type), sd.Name, e.emitConst(sd.InitVal))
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

	// Concrete VTable trampolines & static instances.
	for _, vt := range e.prog.VTables {
		e.emitVTable(&out, vt)
	}
	if len(e.prog.VTables) > 0 {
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
	case mir.TyFormatter:
		return "gr_fmt"
	case mir.TyRef, mir.TyPtr, mir.TyBox:
		return e.cType(t.Elem) + " *"
	case mir.TyStruct, mir.TyEnum, mir.TyDynTrait:
		return t.Name
	case mir.TySlice, mir.TyArray, mir.TyTuple, mir.TyVec, mir.TyOption, mir.TyResult, mir.TyHashMap, mir.TyHashSet, mir.TyRefCell, mir.TyCell, mir.TyBufReader, mir.TyRange, mir.TyFnPtr:
		return "gr_t_" + t.Mangle()
	case mir.TyRc:
		return "gr_t_" + t.Mangle() + " *"
	default:
		return "gr_unit"
	}
}

func (e *emitter) ensureType(t *mir.Type) {
	if t == nil {
		return
	}
	switch t.Kind {
	case mir.TyRef, mir.TyPtr, mir.TyBox:
		// Only recurse into non-struct/enum pointees to avoid cycles; structs/enums are forward-declared.
		if t.Elem != nil && t.Elem.Kind != mir.TyStruct && t.Elem.Kind != mir.TyEnum {
			e.ensureType(t.Elem)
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
			fmt.Fprintf(&e.typeDecls, "struct %s {\n", st.Name)
			if len(st.Fields) == 0 {
				e.typeDecls.WriteString("    uint8_t _zst;\n")
			} else {
				for _, f := range st.Fields {
					fmt.Fprintf(&e.typeDecls, "    %s f_%s;\n", e.cType(f.Type), f.Name)
				}
			}
			e.typeDecls.WriteString("};\n")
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
			e.typeDecls.WriteString("    int64_t tag;\n")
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
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s *ptr; size_t len; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyArray:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		n := t.Len
		if n <= 0 {
			n = 1
		}
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s data[%d]; } %s;\n", e.cType(t.Elem), n, cname)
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
		fmt.Fprintf(&e.typeDecls, "typedef struct { ")
		if len(t.Elems) == 0 {
			e.typeDecls.WriteString("uint8_t _zst; ")
		} else {
			for i, el := range t.Elems {
				fmt.Fprintf(&e.typeDecls, "%s f%d; ", e.cType(el), i)
			}
		}
		fmt.Fprintf(&e.typeDecls, "} %s;\n", cname)
		e.emittedTys[cname] = true
		return
	case mir.TyVec:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		elemC := e.cType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s *ptr; size_t len; size_t cap; } %s;\n", elemC, cname)
		e.emittedTys[cname] = true
		e.emitVecHelpers(t, cname, elemC)
		return
	case mir.TyOption:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { bool is_some; %s val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyResult:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Ok)
		e.ensureType(t.Err)
		fmt.Fprintf(&e.typeDecls, "typedef struct { bool is_ok; union { %s ok; %s err; } u; } %s;\n", e.cType(t.Ok), e.cType(t.Err), cname)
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
		e.ensureType(t.Key)
		e.ensureType(t.Val)
		kC, vC := e.cType(t.Key), e.cType(t.Val)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s key; %s val; } %s_kv;\n", kC, vC, cname)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s_kv *ptr; size_t len; size_t cap; } %s;\n", cname, cname)
		e.emittedTys[cname] = true
		e.emitHashMapHelpers(t, cname, kC, vC)
		return
	case mir.TyHashSet:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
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
		e.ensureType(t.Elem)
		elemC := e.cType(t.Elem)
		fmt.Fprintf(&e.rcDecls, "struct %s { size_t strong; %s val; };\n", boxName, elemC)
		return
	case mir.TyRefCell, mir.TyCell:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		e.ensureType(t.Elem)
		fmt.Fprintf(&e.typeDecls, "typedef struct { %s val; } %s;\n", e.cType(t.Elem), cname)
		e.emittedTys[cname] = true
		return
	case mir.TyFnPtr:
		cname := e.cType(t)
		if e.emittedTys[cname] {
			return
		}
		for _, el := range t.Elems {
			e.ensureType(el)
		}
		e.ensureType(t.Ret)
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
	fmt.Fprintf(&e.helperDecls, `static inline %s %s_new(void) { %s v = { NULL, 0, 0 }; return v; }
static inline %s %s_with_cap(size_t c) {
    %s v = { NULL, 0, c };
    if (c > 0) { v.ptr = (%s *)malloc(c * sizeof(%s)); if (!v.ptr) gr_panic("oom"); }
    return v;
}
static inline void %s_push(%s *v, %s val) {
    if (v->len >= v->cap) {
        size_t nc = v->cap ? v->cap * 2 : 8;
        v->ptr = (%s *)realloc(v->ptr, nc * sizeof(%s));
        if (!v->ptr) gr_panic("oom");
        v->cap = nc;
    }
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
		cname, cname, cname, elemC, elemC,
		cname, cname, elemC, elemC, elemC,
		cname, cname, elemC, cname, cname,
		cname, cname, cname, cname, cname, elemC,
		elemC, cname, cname, elemC, elemC)
}

func (e *emitter) emitHashMapHelpers(ht *mir.Type, cname, kC, vC string) {
	if e.emittedHelp[cname] {
		return
	}
	e.emittedHelp[cname] = true
	eqExpr := "m->ptr[i].key == key"
	if ht.Key.Kind == mir.TyStr {
		eqExpr = "gr_str_eq(m->ptr[i].key, key)"
	} else if ht.Key.Kind == mir.TyString {
		eqExpr = "gr_string_eq(m->ptr[i].key, key)"
	}
	fmt.Fprintf(&e.helperDecls, `static inline %s %s_new(void) { %s m = { NULL, 0, 0 }; return m; }
static inline %s *%s_get_or_insert_zero(%s *m, %s key) {
    for (size_t i = 0; i < m->len; i++) {
        if (%s) return &m->ptr[i].val;
    }
    if (m->len >= m->cap) {
        size_t nc = m->cap ? m->cap * 2 : 8;
        m->ptr = (%s_kv *)realloc(m->ptr, nc * sizeof(%s_kv));
        if (!m->ptr) gr_panic("oom");
        m->cap = nc;
    }
    memset(&m->ptr[m->len], 0, sizeof(%s_kv));
    m->ptr[m->len].key = key;
    return &m->ptr[m->len++].val;
}
static inline %s *%s_find(const %s *m, %s key) {
    for (size_t i = 0; i < m->len; i++) {
        if (%s) return &m->ptr[i].val;
    }
    return NULL;
}
static inline %s *%s_index(const %s *m, %s key) {
    %s *p = %s_find(m, key);
    if (!p) gr_panic("no entry found for key");
    return p;
}
`, cname, cname, cname,
		vC, cname, cname, kC, eqExpr, cname, cname, cname,
		vC, cname, cname, kC, eqExpr,
		vC, cname, cname, kC, vC, cname)
}

func (e *emitter) emitHashSetHelpers(st *mir.Type, cname, elemC string) {
	if e.emittedHelp[cname] {
		return
	}
	e.emittedHelp[cname] = true
	eqExpr := "s->ptr[idx] == val"
	hashExpr := "gr_hash_u64((uint64_t)(uintptr_t)val)"
	if st.Elem.Kind == mir.TyStr {
		eqExpr = "gr_str_eq(s->ptr[idx], val)"
		hashExpr = "gr_hash_bytes(val.ptr, val.len)"
	} else if st.Elem.Kind == mir.TyString {
		eqExpr = "gr_string_eq(s->ptr[idx], val)"
		hashExpr = "gr_hash_bytes(val.ptr, val.len)"
	} else if !st.Elem.IsInt() && st.Elem.Kind != mir.TyChar && st.Elem.Kind != mir.TyBool && st.Elem.Kind != mir.TyPtr && st.Elem.Kind != mir.TyRef {
		hashExpr = fmt.Sprintf("gr_hash_bytes(&val, sizeof(%s))", elemC)
	}
	fmt.Fprintf(&e.helperDecls, `static inline %s %s_new(void) { %s s = { NULL, 0, 0, NULL, 0 }; return s; }
static inline uint64_t %s_hash(%s val) { return %s; }
static inline void %s_rehash(%s *s, size_t nbc) {
    size_t *nb = (size_t *)calloc(nbc, sizeof(size_t));
    if (!nb) gr_panic("oom");
    size_t mask = nbc - 1;
    for (size_t i = 0; i < s->len; i++) {
        size_t pos = (size_t)%s_hash(s->ptr[i]) & mask;
        while (nb[pos] != 0) pos = (pos + 1) & mask;
        nb[pos] = i + 1;
    }
    free(s->buckets);
    s->buckets = nb;
    s->bcap = nbc;
}
static inline bool %s_contains(const %s *s, %s val) {
    if (s->bcap == 0) return false;
    size_t mask = s->bcap - 1;
    size_t pos = (size_t)%s_hash(val) & mask;
    while (s->buckets[pos] != 0) {
        size_t idx = s->buckets[pos] - 1;
        if (%s) return true;
        pos = (pos + 1) & mask;
    }
    return false;
}
static inline bool %s_insert(%s *s, %s val) {
    if (s->bcap == 0 || (s->len + 1) * 10 >= s->bcap * 7) {
        size_t nbc = s->bcap ? s->bcap * 2 : 32;
        %s_rehash(s, nbc);
    }
    size_t mask = s->bcap - 1;
    size_t pos = (size_t)%s_hash(val) & mask;
    while (s->buckets[pos] != 0) {
        size_t idx = s->buckets[pos] - 1;
        if (%s) return false;
        pos = (pos + 1) & mask;
    }
    if (s->len >= s->cap) {
        size_t nc = s->cap ? s->cap * 2 : 16;
        s->ptr = (%s *)realloc(s->ptr, nc * sizeof(%s));
        if (!s->ptr) gr_panic("oom");
        s->cap = nc;
    }
    s->ptr[s->len] = val;
    s->buckets[pos] = s->len + 1;
    s->len++;
    return true;
}
`, cname, cname, cname,
		cname, elemC, hashExpr,
		cname, cname, cname,
		cname, cname, elemC, cname, eqExpr,
		cname, cname, elemC, cname, cname, eqExpr, elemC, elemC)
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
		fmt.Fprintf(out, "    %s _%d; memset(&_%d, 0, sizeof(_%d));\n", e.cType(loc.Type), loc.ID, loc.ID, loc.ID)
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
				s = fmt.Sprintf("(%s).data[_%d]", s, pr.IndexLocal)
			case curTy != nil && (curTy.Kind == mir.TyVec || curTy.Kind == mir.TySlice || curTy.Kind == mir.TyHashSet):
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
		if c.Type != nil && c.Type.Kind == mir.TyI64 {
			if c.Int == math.MinInt64 {
				return "(-9223372036854775807LL - 1)"
			}
			return fmt.Sprintf("%dLL", c.Int)
		}
		return fmt.Sprintf("((%s)%dLL)", e.cType(c.Type), c.Int)
	case mir.ConstUint:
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
			} else if lt != nil && (lt.Kind == mir.TySlice || lt.Kind == mir.TyStr) && rv.CastTy != nil && (rv.CastTy.Kind == mir.TyPtr || rv.CastTy.IsInt()) {
				fmt.Fprintf(out, "    %s = (%s)((%s).ptr);\n", dst, e.cType(rv.CastTy), ls)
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
			fmt.Fprintf(out, "    { size_t %s = (size_t)(%s), %s = (size_t)(%s); (%s).ptr = %s + %s; (%s).len = %s - %s; }\n",
				tlo, loS, thi, hiS, dst, ptrExpr, tlo, dst, thi, tlo)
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
					for i, el := range rv.Elems {
						if i < len(stDef.Fields) {
							fmt.Fprintf(out, "    (%s).f_%s = %s;\n", dst, stDef.Fields[i].Name, e.emitOp(fn, el))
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
	switch rv.Intrinsic {
	case "print_str":
		a := rv.Elems[0]
		if a.Type() != nil && a.Type().Kind == mir.TyString {
			fmt.Fprintf(out, "    gr_print_string(%s);\n", e.emitOp(fn, a))
		} else {
			fmt.Fprintf(out, "    gr_print_str(%s);\n", e.emitOp(fn, a))
		}
	case "eprint_str":
		a := rv.Elems[0]
		if a.Type() != nil && a.Type().Kind == mir.TyString {
			fmt.Fprintf(out, "    gr_eprint_string(%s);\n", e.emitOp(fn, a))
		} else {
			fmt.Fprintf(out, "    gr_eprint_str(%s);\n", e.emitOp(fn, a))
		}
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
	case "vec_clear":
		fmt.Fprintf(out, "    (%s)->len = 0;\n", e.emitOp(fn, rv.Elems[0]))
	case "vec_pop":
		vop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = (%s)->ptr[--(%s)->len]; }\n",
			vop, dst, dst, dst, vop, vop)
	case "vec_get":
		vop := e.emitOp(fn, rv.Elems[0])
		iop := e.emitOp(fn, rv.Elems[1])
		ti := e.nextTmp()
		fmt.Fprintf(out, "    { size_t %s = (size_t)(%s); if (%s < (%s)->len) { (%s).is_some = true; (%s).val = &(%s)->ptr[%s]; } else { (%s).is_some = false; } }\n",
			ti, iop, ti, vop, dst, dst, vop, ti, dst)
	case "vec_as_slice", "vec_as_mut_slice":
		vop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    (%s).ptr = (%s)->ptr; (%s).len = (%s)->len;\n", dst, vop, dst, vop)
	case "array_as_slice":
		aop := e.emitOp(fn, rv.Elems[0])
		at := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    (%s).ptr = (%s)->data; (%s).len = %d;\n", dst, aop, dst, at.Len)
	case "copy_from_slice":
		dop := e.emitOp(fn, rv.Elems[0])
		sop := e.emitOp(fn, rv.Elems[1])
		elemC := e.cType(rv.Elems[1].Type().Elem)
		fmt.Fprintf(out, "    if ((%s).len > 0) memcpy((%s)->ptr, (%s).ptr, (%s).len * sizeof(%s));\n", sop, dop, sop, sop, elemC)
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
		if dt != nil && dt.Kind == mir.TyArray {
			fmt.Fprintf(out, "    %s = (%s)((%s)->data);\n", dst, e.cType(rv.Type), sop)
		} else {
			fmt.Fprintf(out, "    %s = (%s)((%s)->ptr);\n", dst, e.cType(rv.Type), sop)
		}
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
		fmt.Fprintf(out, "    %s = gr_string_new(); gr_string_reserve(&%s, (size_t)(%s));\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "string_clear":
		fmt.Fprintf(out, "    (%s)->len = 0;\n", e.emitOp(fn, rv.Elems[0]))
	case "str_from_utf8":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; (%s).is_ok = true; (%s).u.ok = gr_str_lit((const char *)%s.ptr, %s.len); }\n",
			e.cType(rv.Elems[0].Type()), ts, sop, dst, dst, ts, ts)
	case "string_from_str":
		fmt.Fprintf(out, "    %s = gr_string_from_str(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "string_from_utf8":
		vop := e.emitOp(fn, rv.Elems[0])
		tv := e.nextTmp()
		fmt.Fprintf(out, "    { %s %s = %s; (%s).is_ok = true; (%s).u.ok = gr_string_from_str(gr_str_lit((const char *)%s.ptr, %s.len)); }\n",
			e.cType(rv.Elems[0].Type()), tv, vop, dst, dst, tv, tv)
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
	case "string_push_char":
		fmt.Fprintf(out, "    gr_string_push_char(%s, %s);\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_as_bytes":
		sop := e.emitOp(fn, rv.Elems[0])
		ts := e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; (%s).ptr = (uint8_t *)%s.ptr; (%s).len = %s.len; }\n", ts, sop, dst, ts, dst, ts)
	case "str_trim":
		fmt.Fprintf(out, "    %s = gr_str_trim(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "str_parse":
		target := rv.TyArgs[0]
		sop := e.emitOp(fn, rv.Elems[0])
		ts, tb, te := e.nextTmp(), e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = gr_str_trim(%s); char %s[128]; size_t _n = %s.len < 127 ? %s.len : 127; memcpy(%s, %s.ptr, _n); %s[_n] = '\\0'; char *%s = NULL;\n",
			ts, sop, tb, ts, ts, tb, ts, tb, te)
		switch {
		case target.Kind == mir.TyF32:
			fmt.Fprintf(out, "      float _v = strtof(%s, &%s); if (%s == %s || *%s != '\\0') { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"parse float error\", 17)); } else { (%s).is_ok = true; (%s).u.ok = _v; } }\n",
				tb, te, te, tb, te, dst, dst, dst, dst)
		case target.Kind == mir.TyF64:
			fmt.Fprintf(out, "      double _v = strtod(%s, &%s); if (%s == %s || *%s != '\\0') { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"parse float error\", 17)); } else { (%s).is_ok = true; (%s).u.ok = _v; } }\n",
				tb, te, te, tb, te, dst, dst, dst, dst)
		case target.IsUnsignedInt():
			fmt.Fprintf(out, "      unsigned long long _v = strtoull(%s, &%s, 10); if (%s == %s || *%s != '\\0') { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"parse int error\", 15)); } else { (%s).is_ok = true; (%s).u.ok = (%s)_v; } }\n",
				tb, te, te, tb, te, dst, dst, dst, dst, e.cType(target))
		default:
			fmt.Fprintf(out, "      long long _v = strtoll(%s, &%s, 10); if (%s == %s || *%s != '\\0') { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"parse int error\", 15)); } else { (%s).is_ok = true; (%s).u.ok = (%s)_v; } }\n",
				tb, te, te, tb, te, dst, dst, dst, dst, e.cType(target))
		}
	case "box_new":
		elemC := e.cType(rv.Type.Elem)
		fmt.Fprintf(out, "    %s = (%s *)malloc(sizeof(%s)); *(%s) = %s;\n", dst, elemC, elemC, dst, e.emitOp(fn, rv.Elems[0]))
	case "option_some":
		fmt.Fprintf(out, "    (%s).is_some = true; (%s).val = %s;\n", dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "option_none":
		fmt.Fprintf(out, "    (%s).is_some = false;\n", dst)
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
		tp := e.nextTmp()
		fmt.Fprintf(out, "    { %s *%s = %s_get_or_insert_zero(%s, %s); *%s = %s; (%s).is_some = false; }\n",
			e.cType(ht.Val), tp, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), tp, e.emitOp(fn, rv.Elems[2]), dst)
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
	case "hashmap_contains_key":
		ht := rv.Elems[0].Type().Elem
		cname := e.cType(ht)
		fmt.Fprintf(out, "    %s = (%s_find(%s, %s) != NULL);\n", dst, cname, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "hashset_new":
		fmt.Fprintf(out, "    %s = %s_new();\n", dst, e.cType(rv.Type))
	case "hashset_insert":
		st := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    %s = %s_insert(%s, %s);\n", dst, e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "hashset_contains":
		st := rv.Elems[0].Type().Elem
		fmt.Fprintf(out, "    %s = %s_contains(%s, %s);\n", dst, e.cType(st), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "rc_new":
		boxName := "gr_t_" + rv.Type.Mangle()
		fmt.Fprintf(out, "    %s = (%s *)malloc(sizeof(%s)); %s->strong = 1; %s->val = %s;\n", dst, boxName, boxName, dst, dst, e.emitOp(fn, rv.Elems[0]))
	case "rc_clone":
		rop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = %s; if (%s) (%s)->strong++;\n", dst, rop, dst, dst)
	case "rc_as_ptr":
		fmt.Fprintf(out, "    %s = &((%s)->val);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "rc_strong_count":
		fmt.Fprintf(out, "    %s = (%s)->strong;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "refcell_new", "cell_new":
		fmt.Fprintf(out, "    (%s).val = %s;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "refcell_borrow", "refcell_borrow_mut":
		fmt.Fprintf(out, "    %s = &((%s)->val);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cell_get":
		fmt.Fprintf(out, "    %s = (%s)->val;\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "cell_set":
		fmt.Fprintf(out, "    (%s)->val = %s;\n", e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "path_exists":
		fmt.Fprintf(out, "    %s = gr_path_exists(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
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
	case "str_lines":
		ts, ti, tstart := e.nextTmp(), e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); size_t %s = 0; for (size_t %s = 0; %s < %s.len; %s++) { if (%s.ptr[%s] == '\\n') { size_t _end = %s; if (_end > %s && %s.ptr[_end-1] == '\\r') _end--; %s_push(&%s, gr_str_lit(%s.ptr + %s, _end - %s)); %s = %s + 1; } } if (%s < %s.len) %s_push(&%s, gr_str_lit(%s.ptr + %s, %s.len - %s)); }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, tstart, ti, ti, ts, ti, ts, ti, ti, tstart, ts, vname, dst, ts, tstart, tstart, tstart, ti, tstart, ts, vname, dst, ts, tstart, ts, tstart)
	case "str_chars":
		ts, ti := e.nextTmp(), e.nextTmp()
		vname := e.cType(rv.Type)
		fmt.Fprintf(out, "    { gr_str %s = %s; %s = %s_new(); for (size_t %s = 0; %s < %s.len; ) { uint8_t _b = (uint8_t)%s.ptr[%s]; uint32_t _cp = _b; size_t _step = 1; if ((_b & 0xE0) == 0xC0 && %s+1 < %s.len) { _cp = ((_b & 0x1F) << 6) | ((uint8_t)%s.ptr[%s+1] & 0x3F); _step = 2; } else if ((_b & 0xF0) == 0xE0 && %s+2 < %s.len) { _cp = ((_b & 0x0F) << 12) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+2] & 0x3F); _step = 3; } else if ((_b & 0xF8) == 0xF0 && %s+3 < %s.len) { _cp = ((_b & 0x07) << 18) | (((uint8_t)%s.ptr[%s+1] & 0x3F) << 12) | (((uint8_t)%s.ptr[%s+2] & 0x3F) << 6) | ((uint8_t)%s.ptr[%s+3] & 0x3F); _step = 4; } %s_push(&%s, _cp); %s += _step; } }\n",
			ts, e.emitOp(fn, rv.Elems[0]), dst, vname, ti, ti, ts, ts, ti, ti, ts, ts, ti, ti, ts, ts, ti, ts, ti, ti, ts, ts, ti, ts, ti, ts, ti, vname, dst, ti)
	case "str_contains":
		fmt.Fprintf(out, "    %s = gr_str_contains(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_starts_with":
		fmt.Fprintf(out, "    %s = gr_str_starts_with(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_ends_with":
		fmt.Fprintf(out, "    %s = gr_str_ends_with(%s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "str_replace":
		fmt.Fprintf(out, "    %s = gr_str_replace(%s, %s, %s);\n", dst, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
	case "char_is_ascii":
		fmt.Fprintf(out, "    %s = ((uint32_t)(%s) <= 0x7Fu);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "char_is_alphabetic", "char_is_ascii_alphabetic":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = ((_c >= 'a' && _c <= 'z') || (_c >= 'A' && _c <= 'Z') || _c >= 0x80u); }\n", a, dst)
	case "char_is_alphanumeric", "char_is_ascii_alphanumeric":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = ((_c >= 'a' && _c <= 'z') || (_c >= 'A' && _c <= 'Z') || (_c >= '0' && _c <= '9') || _c >= 0x80u); }\n", a, dst)
	case "char_is_numeric", "char_is_ascii_digit":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c >= '0' && _c <= '9'); }\n", a, dst)
	case "char_is_ascii_hexdigit":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = ((_c >= '0' && _c <= '9') || (_c >= 'a' && _c <= 'f') || (_c >= 'A' && _c <= 'F')); }\n", a, dst)
	case "char_is_whitespace", "char_is_ascii_whitespace":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c == ' ' || _c == '\\t' || _c == '\\n' || _c == '\\r' || _c == '\\x0c'); }\n", a, dst)
	case "char_is_uppercase", "char_is_ascii_uppercase":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c >= 'A' && _c <= 'Z'); }\n", a, dst)
	case "char_is_lowercase", "char_is_ascii_lowercase":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    { uint32_t _c = (uint32_t)(%s); %s = (_c >= 'a' && _c <= 'z'); }\n", a, dst)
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
	case "math_tan", "math_tanh":
		cfn := strings.TrimPrefix(rv.Intrinsic, "math_")
		if rv.Type.Kind == mir.TyF32 {
			cfn += "f"
		}
		fmt.Fprintf(out, "    %s = %s(%s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]))
	case "int_count_ones":
		fmt.Fprintf(out, "    %s = (uint32_t)__builtin_popcountll((uint64_t)(%s));\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "int_leading_zeros":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s) == 0 ? (uint32_t)(sizeof(%s)*8) : (uint32_t)(__builtin_clzll((uint64_t)(%s)) - (64 - (int)(sizeof(%s)*8)));\n", dst, a, a, a, a)
	case "int_trailing_zeros":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (%s) == 0 ? (uint32_t)(sizeof(%s)*8) : (uint32_t)__builtin_ctzll((uint64_t)(%s));\n", dst, a, a, a)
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
	case "env_var":
		tk, tv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); const char *%s = getenv(%s); free(%s); if (%s) { (%s).is_ok = true; (%s).u.ok = gr_string_from_str(gr_str_lit(%s, strlen(%s))); } else { (%s).is_ok = false; (%s).u.err = gr_string_from_str(gr_str_lit(\"not present\", 11)); } }\n",
			tk, e.emitOp(fn, rv.Elems[0]), tv, tk, tk, tv, dst, dst, tv, tv, dst, dst)
	case "env_var_os":
		tk, tv := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { char *%s = gr_cstr_dup(%s); const char *%s = getenv(%s); free(%s); if (%s) { (%s).is_some = true; (%s).val = gr_string_from_str(gr_str_lit(%s, strlen(%s))); } else { (%s).is_some = false; } }\n",
			tk, e.emitOp(fn, rv.Elems[0]), tv, tk, tk, tv, dst, dst, tv, tv, dst)
	case "path_join":
		ta, tb := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "    { gr_str %s = %s; gr_str %s = %s; %s = gr_string_new(); if (%s.len > 0 && %s.ptr[0] == '/') { gr_string_push_str(&%s, %s); } else { gr_string_push_str(&%s, %s); if (%s.len > 0 && %s.ptr[%s.len-1] != '/') gr_string_push_cstr(&%s, \"/\"); gr_string_push_str(&%s, %s); } }\n",
			ta, e.emitOp(fn, rv.Elems[0]), tb, e.emitOp(fn, rv.Elems[1]), dst, tb, tb, dst, tb, dst, ta, ta, ta, ta, dst, dst, tb)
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
	case "instant_elapsed":
		fmt.Fprintf(out, "    %s = gr_instant_elapsed(%s);\n", dst, e.emitOp(fn, rv.Elems[0]))
	case "dur_subsec_millis":
		a := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    %s = (uint32_t)(((%s) - floor(%s)) * 1000.0);\n", dst, a, a)
	case "stdout_flush":
		out.WriteString("    fflush(stdout);\n")
	case "process_exit":
		fmt.Fprintf(out, "    exit((int)(%s));\n", e.emitOp(fn, rv.Elems[0]))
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
	case "int_to_le_bytes", "int_to_ne_bytes":
		ct := e.cType(rv.Elems[0].Type())
		fmt.Fprintf(out, "    { %s _v = %s; memcpy((%s).data, &_v, sizeof(_v)); }\n", ct, e.emitOp(fn, rv.Elems[0]), dst)
	case "int_to_be_bytes":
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
			fmt.Fprintf(out, "    %s = (%s) < 0 ? -(%s) : (%s);\n", dst, a, a, a)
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
	case "math_powi":
		cfn := "gr_powi_f64"
		if rv.Type.Kind == mir.TyF32 {
			cfn = "gr_powi_f32"
		}
		fmt.Fprintf(out, "    %s = %s(%s, %s);\n", dst, cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "math_pow":
		if rv.Type.IsUnsignedInt() {
			fmt.Fprintf(out, "    %s = (%s)gr_pow_u64((uint64_t)(%s), (uint32_t)(%s));\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		} else {
			fmt.Fprintf(out, "    %s = (%s)gr_pow_i64((int64_t)(%s), (uint32_t)(%s));\n", dst, e.cType(rv.Type), e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
		}
	case "math_min", "math_max":
		a, b := e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1])
		op := "<"
		if rv.Intrinsic == "math_max" {
			op = ">"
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
	case "int_rotate_right":
		cfn := "gr_rotr32"
		if rv.Type.Kind == mir.TyU64 || rv.Type.Kind == mir.TyI64 {
			cfn = "gr_rotr64"
		}
		fmt.Fprintf(out, "    %s = (%s)%s(%s, %s);\n", dst, e.cType(rv.Type), cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "int_rotate_left":
		cfn := "gr_rotl32"
		if rv.Type.Kind == mir.TyU64 || rv.Type.Kind == mir.TyI64 {
			cfn = "gr_rotl64"
		}
		fmt.Fprintf(out, "    %s = (%s)%s(%s, %s);\n", dst, e.cType(rv.Type), cfn, e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]))
	case "static_load":
		fmt.Fprintf(out, "    %s = %s;\n", dst, rv.AggName)
	case "static_store":
		fmt.Fprintf(out, "    %s = %s;\n", rv.AggName, e.emitOp(fn, rv.Elems[0]))
	case "dyn_make":
		fmt.Fprintf(out, "    (%s).data = (void *)(%s); (%s).vt = &%s;\n", dst, e.emitOp(fn, rv.Elems[0]), dst, rv.AggName)
	case "dyn_drop":
		dop := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s).vt && (%s).vt->drop_fn) (%s).vt->drop_fn((%s).data);\n", dop, dop, dop, dop)
	case "range_new":
		fmt.Fprintf(out, "    (%s).start = %s; (%s).end = %s;\n", dst, e.emitOp(fn, rv.Elems[0]), dst, e.emitOp(fn, rv.Elems[1]))
	case "slice_iter_next":
		s := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s).is_some = true; (%s).val = (%s)->ptr; (%s)->ptr++; (%s)->len--; }\n", s, dst, dst, dst, s, s, s)
	case "slice_iter_next_back":
		s := e.emitOp(fn, rv.Elems[0])
		fmt.Fprintf(out, "    if ((%s)->len == 0) { (%s).is_some = false; } else { (%s)->len--; (%s).is_some = true; (%s).val = (%s)->ptr + (%s)->len; }\n", s, dst, s, dst, dst, s, s)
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
		e.emitFormatValue(out, fn, "&"+dst, arg, piece.Spec)
	}
}

func (e *emitter) emitFormatValue(out *strings.Builder, fn *mir.Function, bufExpr string, arg mir.Operand, spec syntax.FmtSpec) {
	ty := arg.Type()
	valS := e.emitOp(fn, arg)
	// Strip refs for formatting primitives / strings / structs
	for ty != nil && ty.Kind == mir.TyRef {
		valS = fmt.Sprintf("(*(%s))", valS)
		ty = ty.Elem
	}
	fillC := byte(' ')
	if spec.Zero {
		fillC = '0'
	}
	if spec.Fill != 0 && spec.Fill < 128 {
		fillC = byte(spec.Fill)
	}
	alignC := spec.Align
	width := spec.Width
	prec := spec.Prec
	traitKey := spec.Trait
	if spec.Alternate && traitKey != "" {
		traitKey = "#" + traitKey
	}
	traitS := cQuote(traitKey)

	if ty == nil || ty.Kind == mir.TyUnit {
		fmt.Fprintf(out, "    gr_fmt_push_padded(%s, gr_str_lit(\"()\", 2), '%c', %d, %d, '<');\n", bufExpr, fillC, alignC, width)
		return
	}
	switch ty.Kind {
	case mir.TyBool:
		fmt.Fprintf(out, "    gr_fmt_bool(%s, %s, '%c', %d, %d);\n", bufExpr, valS, fillC, alignC, width)
	case mir.TyChar:
		tc := e.nextTmp()
		if spec.Trait == "?" {
			fmt.Fprintf(out, "    { gr_string %s = gr_string_new(); gr_string_push_cstr(&%s, \"'\"); gr_string_push_char(&%s, %s); gr_string_push_cstr(&%s, \"'\"); gr_fmt_push_padded(%s, gr_string_as_str(%s), '%c', %d, %d, '<'); }\n",
				tc, tc, tc, valS, tc, bufExpr, tc, fillC, alignC, width)
		} else {
			fmt.Fprintf(out, "    { gr_string %s = gr_string_new(); gr_string_push_char(&%s, %s); gr_fmt_push_padded(%s, gr_string_as_str(%s), '%c', %d, %d, '<'); }\n",
				tc, tc, valS, bufExpr, tc, fillC, alignC, width)
		}
	case mir.TyI8, mir.TyI16, mir.TyI32, mir.TyI64, mir.TyI128, mir.TyIsize:
		fmt.Fprintf(out, "    gr_fmt_i64(%s, (int64_t)(%s), '%c', %d, %d, %s);\n", bufExpr, valS, fillC, alignC, width, traitS)
	case mir.TyU8, mir.TyU16, mir.TyU32, mir.TyU64, mir.TyU128, mir.TyUsize:
		fmt.Fprintf(out, "    gr_fmt_u64(%s, (uint64_t)(%s), '%c', %d, %d, %s);\n", bufExpr, valS, fillC, alignC, width, traitS)
	case mir.TyF32:
		fmt.Fprintf(out, "    gr_fmt_f32(%s, %s, '%c', %d, %d, %d);\n", bufExpr, valS, fillC, alignC, width, prec)
	case mir.TyF64:
		fmt.Fprintf(out, "    gr_fmt_f64(%s, %s, '%c', %d, %d, %d);\n", bufExpr, valS, fillC, alignC, width, prec)
	case mir.TyStr:
		if spec.Trait == "?" {
			fmt.Fprintf(out, "    gr_string_push_cstr(%s, \"\\\"\"); gr_string_push_str(%s, %s); gr_string_push_cstr(%s, \"\\\"\");\n", bufExpr, bufExpr, valS, bufExpr)
		} else {
			fmt.Fprintf(out, "    gr_fmt_push_padded(%s, %s, '%c', %d, %d, '<');\n", bufExpr, valS, fillC, alignC, width)
		}
	case mir.TyString:
		if spec.Trait == "?" {
			fmt.Fprintf(out, "    gr_string_push_cstr(%s, \"\\\"\"); gr_string_push_str(%s, gr_string_as_str(%s)); gr_string_push_cstr(%s, \"\\\"\");\n", bufExpr, bufExpr, valS, bufExpr)
		} else {
			fmt.Fprintf(out, "    gr_fmt_push_padded(%s, gr_string_as_str(%s), '%c', %d, %d, '<');\n", bufExpr, valS, fillC, alignC, width)
		}
	case mir.TyStruct, mir.TyEnum:
		// Check for user `impl fmt::Display` when spec.Trait == ""
		dispName := "gr_fn_" + ty.Mangle() + "__Display__fmt"
		if spec.Trait == "" {
			if _, ok := e.fnByName[dispName]; ok {
				tv, tf := e.nextTmp(), e.nextTmp()
				fmt.Fprintf(out, "    { %s %s = %s; gr_fmt %s = { %s }; %s(&%s, %s); }\n",
					e.cType(ty), tv, valS, tf, bufExpr, dispName, tv, tf)
				return
			}
		}
		e.emitFormatValueRaw(out, bufExpr, valS, ty, true)
	default:
		e.emitFormatValueRaw(out, bufExpr, valS, ty, spec.Trait == "?")
	}
}

func (e *emitter) emitFormatValueRaw(out *strings.Builder, bufExpr, exprS string, ty *mir.Type, debugMode bool) {
	if ty == nil {
		return
	}
	for ty != nil && (ty.Kind == mir.TyRef || ty.Kind == mir.TyBox || ty.Kind == mir.TyRc) {
		if ty.Kind == mir.TyRc {
			exprS = fmt.Sprintf("((%s)->val)", exprS)
		} else {
			exprS = fmt.Sprintf("(*(%s))", exprS)
		}
		ty = ty.Elem
	}
	if ty == nil || ty.Kind == mir.TyUnit {
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"()\");\n", bufExpr)
		return
	}
	switch ty.Kind {
	case mir.TyBool:
		fmt.Fprintf(out, "      gr_fmt_bool(%s, %s, ' ', 0, 0);\n", bufExpr, exprS)
	case mir.TyChar:
		if debugMode {
			fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"'\"); gr_string_push_char(%s, %s); gr_string_push_cstr(%s, \"'\");\n", bufExpr, bufExpr, exprS, bufExpr)
		} else {
			fmt.Fprintf(out, "      gr_string_push_char(%s, %s);\n", bufExpr, exprS)
		}
	case mir.TyI8, mir.TyI16, mir.TyI32, mir.TyI64, mir.TyI128, mir.TyIsize:
		fmt.Fprintf(out, "      gr_fmt_i64(%s, (int64_t)(%s), ' ', 0, 0, \"\");\n", bufExpr, exprS)
	case mir.TyU8, mir.TyU16, mir.TyU32, mir.TyU64, mir.TyU128, mir.TyUsize:
		fmt.Fprintf(out, "      gr_fmt_u64(%s, (uint64_t)(%s), ' ', 0, 0, \"\");\n", bufExpr, exprS)
	case mir.TyF32:
		fmt.Fprintf(out, "      gr_fmt_f32(%s, %s, ' ', 0, 0, -1);\n", bufExpr, exprS)
	case mir.TyF64:
		fmt.Fprintf(out, "      gr_fmt_f64(%s, %s, ' ', 0, 0, -1);\n", bufExpr, exprS)
	case mir.TyStr:
		if debugMode {
			fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"\\\"\"); gr_string_push_str(%s, %s); gr_string_push_cstr(%s, \"\\\"\");\n", bufExpr, bufExpr, exprS, bufExpr)
		} else {
			fmt.Fprintf(out, "      gr_string_push_str(%s, %s);\n", bufExpr, exprS)
		}
	case mir.TyString:
		if debugMode {
			fmt.Fprintf(out, "      gr_string_push_cstr(%s, \"\\\"\"); gr_string_push_str(%s, gr_string_as_str(%s)); gr_string_push_cstr(%s, \"\\\"\");\n", bufExpr, bufExpr, exprS, bufExpr)
		} else {
			fmt.Fprintf(out, "      gr_string_push_str(%s, gr_string_as_str(%s));\n", bufExpr, exprS)
		}
	case mir.TyVec, mir.TySlice:
		tv, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; gr_string_push_cstr(%s, \"[\"); for (size_t %s = 0; %s < %s.len; %s++) { if (%s > 0) gr_string_push_cstr(%s, \", \");\n",
			e.cType(ty), tv, exprS, bufExpr, ti, ti, tv, ti, ti, bufExpr)
		e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.ptr[%s]", tv, ti), ty.Elem, true)
		fmt.Fprintf(out, "      } gr_string_push_cstr(%s, \"]\"); }\n", bufExpr)
	case mir.TyArray:
		tv, ti := e.nextTmp(), e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; gr_string_push_cstr(%s, \"[\"); for (size_t %s = 0; %s < %d; %s++) { if (%s > 0) gr_string_push_cstr(%s, \", \");\n",
			e.cType(ty), tv, exprS, bufExpr, ti, ti, ty.Len, ti, ti, bufExpr)
		e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.data[%s]", tv, ti), ty.Elem, true)
		fmt.Fprintf(out, "      } gr_string_push_cstr(%s, \"]\"); }\n", bufExpr)
	case mir.TyTuple:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; gr_string_push_cstr(%s, \"(\");\n", e.cType(ty), tv, exprS, bufExpr)
		for i, et := range ty.Elems {
			if i > 0 {
				fmt.Fprintf(out, "        gr_string_push_cstr(%s, \", \");\n", bufExpr)
			}
			e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.f%d", tv, i), et, true)
		}
		if len(ty.Elems) == 1 {
			fmt.Fprintf(out, "        gr_string_push_cstr(%s, \",\");\n", bufExpr)
		}
		fmt.Fprintf(out, "        gr_string_push_cstr(%s, \")\"); }\n", bufExpr)
	case mir.TyOption:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; if (%s.is_some) { gr_string_push_cstr(%s, \"Some(\");\n", e.cType(ty), tv, exprS, tv, bufExpr)
		e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.val", tv), ty.Elem, true)
		fmt.Fprintf(out, "        gr_string_push_cstr(%s, \")\"); } else { gr_string_push_cstr(%s, \"None\"); } }\n", bufExpr, bufExpr)
	case mir.TyResult:
		tv := e.nextTmp()
		fmt.Fprintf(out, "      { %s %s = %s; if (%s.is_ok) { gr_string_push_cstr(%s, \"Ok(\");\n", e.cType(ty), tv, exprS, tv, bufExpr)
		e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.u.ok", tv), ty.Ok, true)
		fmt.Fprintf(out, "        gr_string_push_cstr(%s, \")\"); } else { gr_string_push_cstr(%s, \"Err(\");\n", bufExpr, bufExpr)
		e.emitFormatValueRaw(out, bufExpr, fmt.Sprintf("%s.u.err", tv), ty.Err, true)
		fmt.Fprintf(out, "        gr_string_push_cstr(%s, \")\"); } }\n", bufExpr)
	case mir.TyStruct:
		if stDef := e.structByKey[ty.Name]; stDef != nil {
			fnName := e.ensureDbgHelper(ty)
			fmt.Fprintf(out, "      %s(%s, %s);\n", fnName, bufExpr, exprS)
			return
		}
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.Name+">"))
	case mir.TyEnum:
		if enDef := e.enumByKey[ty.Name]; enDef != nil {
			fnName := e.ensureDbgHelper(ty)
			fmt.Fprintf(out, "      %s(%s, %s);\n", fnName, bufExpr, exprS)
			return
		}
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.Name+">"))
	default:
		fmt.Fprintf(out, "      gr_string_push_cstr(%s, %s);\n", bufExpr, cQuote("<"+ty.String()+">"))
	}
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
		if len(stDef.Fields) == 0 {
			fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(stDef.Rust))
		} else if stDef.Tuple {
			fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(stDef.Rust+"("))
			for fi, fld := range stDef.Fields {
				if fi > 0 {
					body.WriteString("    gr_string_push_cstr(buf, \", \");\n")
				}
				e.emitFormatValueRaw(&body, "buf", fmt.Sprintf("val.f_%s", fld.Name), fld.Type, true)
			}
			body.WriteString("    gr_string_push_cstr(buf, \")\");\n")
		} else {
			fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(stDef.Rust+" { "))
			for fi, fld := range stDef.Fields {
				if fi > 0 {
					body.WriteString("    gr_string_push_cstr(buf, \", \");\n")
				}
				fmt.Fprintf(&body, "    gr_string_push_cstr(buf, %s);\n", cQuote(fld.Name+": "))
				e.emitFormatValueRaw(&body, "buf", fmt.Sprintf("val.f_%s", fld.Name), fld.Type, true)
			}
			body.WriteString("    gr_string_push_cstr(buf, \" }\");\n")
		}
	case mir.TyEnum:
		enDef := e.enumByKey[ty.Name]
		body.WriteString("    switch (val.tag) {\n")
		for vi, v := range enDef.Variants {
			fmt.Fprintf(&body, "    case %dLL:\n", v.Disc)
			if len(v.Fields) == 0 {
				fmt.Fprintf(&body, "        gr_string_push_cstr(buf, %s);\n", cQuote(v.Name))
			} else if v.Tuple {
				fmt.Fprintf(&body, "        gr_string_push_cstr(buf, %s);\n", cQuote(v.Name+"("))
				for fi, fld := range v.Fields {
					if fi > 0 {
						body.WriteString("        gr_string_push_cstr(buf, \", \");\n")
					}
					e.emitFormatValueRaw(&body, "buf", fmt.Sprintf("val.u.v%d.f_%s", vi, fld.Name), fld.Type, true)
				}
				body.WriteString("        gr_string_push_cstr(buf, \")\");\n")
			} else {
				fmt.Fprintf(&body, "        gr_string_push_cstr(buf, %s);\n", cQuote(v.Name+" { "))
				for fi, fld := range v.Fields {
					if fi > 0 {
						body.WriteString("        gr_string_push_cstr(buf, \", \");\n")
					}
					fmt.Fprintf(&body, "        gr_string_push_cstr(buf, %s);\n", cQuote(fld.Name+": "))
					e.emitFormatValueRaw(&body, "buf", fmt.Sprintf("val.u.v%d.f_%s", vi, fld.Name), fld.Type, true)
				}
				body.WriteString("        gr_string_push_cstr(buf, \" }\");\n")
			}
			body.WriteString("        break;\n")
		}
		body.WriteString("    }\n")
	}
	body.WriteString("}\n")
	e.eqDecls.WriteString(body.String())
	return fnName
}

func (e *emitter) needsStructuralEq(lt, rt *mir.Type) bool {
	if lt == nil || rt == nil {
		return false
	}
	isAgg := func(t *mir.Type) bool {
		switch t.Kind {
		case mir.TyArray, mir.TySlice, mir.TyTuple, mir.TyStruct, mir.TyEnum, mir.TyOption, mir.TyResult, mir.TyVec, mir.TyString, mir.TyStr, mir.TyBox, mir.TyRef:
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
	// Auto-deref matching refs/boxes for Rust's `&T == &T` value equality!
	for lt != nil && (lt.Kind == mir.TyRef || lt.Kind == mir.TyBox) {
		ls = fmt.Sprintf("(*(%s))", ls)
		lt = lt.Elem
	}
	for rt != nil && (rt.Kind == mir.TyRef || rt.Kind == mir.TyBox) {
		rs = fmt.Sprintf("(*(%s))", rs)
		rt = rt.Elem
	}
	if lt == nil || rt == nil {
		return "true"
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
	default:
		body.WriteString("    return memcmp(&a, &b, sizeof(a)) == 0;\n")
	}
	body.WriteString("}\n")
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
		fmt.Fprintf(out, "    gr_panic_str(%s);\n", e.emitOp(fn, t.PanicMsg))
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
	slots = append(slots, dropName)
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
		} else {
			out.WriteString("    gr_panic(\"unimplemented dyn trait method\");\n")
		}
		out.WriteString("}\n")
		slots = append(slots, trampName)
	}
	fmt.Fprintf(out, "static const %s_vt %s = { %s };\n", dt.Name, vt.Name, strings.Join(slots, ", "))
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
