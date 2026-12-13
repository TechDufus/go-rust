package interp

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// nativeTyArgs resolves explicit generic arguments for a native call.
func (in *Interp) nativeTyArgs(args *syntax.GenericArgs, fr *Frame) []*Ty {
	if args == nil || fr == nil {
		return nil
	}
	var out []*Ty
	for _, a := range args.Args {
		if a.Type != nil && a.AssocName == "" {
			out = append(out, in.resolveTy(a.Type, fr))
		}
	}
	return out
}

// tyArg returns the i-th explicit generic argument of the current native
// call, or want when absent.
func (in *Interp) tyArg(i int, want *Ty) *Ty {
	if i < len(in.tyArgs) {
		return in.tyArgs[i]
	}
	return want
}

// rustTypeName renders a type the way std::any::type_name does.
func rustTypeName(t *Ty) string {
	if t == nil {
		return "_"
	}
	switch t.K {
	case TyParam:
		return t.Name
	case TyInfer:
		return "_"
	case TyNever:
		return "!"
	case TyDyn:
		var names []string
		for _, tr := range t.Traits {
			names = append(names, typePathPrefix(tr.Mod)+tr.Name)
		}
		return "dyn " + strings.Join(names, " + ")
	}
	d := t.Def
	switch d {
	case refDef:
		if t.Mut {
			return "&mut " + rustTypeName(t.arg(0))
		}
		return "&" + rustTypeName(t.arg(0))
	case ptrDef:
		if t.Mut {
			return "*mut " + rustTypeName(t.arg(0))
		}
		return "*const " + rustTypeName(t.arg(0))
	case sliceDef:
		return "[" + rustTypeName(t.arg(0)) + "]"
	case arrayDef:
		return "[" + rustTypeName(t.arg(0)) + "; " + itoa(t.Len) + "]"
	case tupleDef:
		var parts []string
		for _, a := range t.Args {
			parts = append(parts, rustTypeName(a))
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	name := d.Name
	if d.Kind != TDPrim {
		name = stdTypePath(d) + d.Name
	}
	if len(t.Args) == 0 {
		return name
	}
	var parts []string
	for _, a := range t.Args {
		parts = append(parts, rustTypeName(a))
	}
	return name + "<" + strings.Join(parts, ", ") + ">"
}

// stdPaths are the defining paths std types report through type_name.
var stdPaths = map[string]string{
	"String": "alloc::string::", "Vec": "alloc::vec::", "Box": "alloc::boxed::",
	"Rc": "alloc::rc::", "Arc": "alloc::sync::", "HashMap": "std::collections::hash::map::",
	"HashSet": "std::collections::hash::set::", "BTreeMap": "alloc::collections::btree::map::",
	"Option": "core::option::", "Result": "core::result::", "RefCell": "core::cell::",
	"Cell": "core::cell::",
}

func stdTypePath(d *TypeDef) string {
	if p, ok := stdPaths[d.Name]; ok && (d.Mod == nil || d.Kind == TDNative || d.Mod.Crate.Name == "std") {
		return p
	}
	return typePathPrefix(d.Mod)
}

// typePathPrefix renders a module path as `crate_name::a::b::`.
func typePathPrefix(m *Module) string {
	if m == nil {
		return ""
	}
	m = realModule(m)
	var parts []string
	for ; m != nil; m = m.Parent {
		if m.Parent == nil {
			if m.Crate.Name == "std" {
				parts = append(parts, "core")
			} else {
				parts = append(parts, crateName)
			}
			break
		}
		parts = append(parts, m.Name)
	}
	var sb strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		sb.WriteString(parts[i])
		sb.WriteString("::")
	}
	return sb.String()
}

// crateName is the name rustc gives a single-file crate (the file stem).
var crateName = "main"

// typeIdName produces a canonical type key for std::any::TypeId, preserving
// higher-rank lifetime binders with De Bruijn indices and alpha-renaming, as
// well as distinct identities for anonymous closure types.
func typeIdName(t *Ty) string {
	var c tidCanon
	return c.render(t, nil, false)
}

type tidLtRef struct {
	binder   *tidBinder
	idx      int
	isStatic bool
}

type tidBinder struct {
	bound  map[string]int // source name -> canonical index (-1 until first use)
	next   int
	inputs []tidLtRef // lifetimes appearing in top-level input positions
}

type tidCanon struct {
	stack []*tidBinder
}

func (c *tidCanon) formatRef(r tidLtRef) string {
	if r.isStatic || r.binder == nil {
		return "'static"
	}
	for i := len(c.stack) - 1; i >= 0; i-- {
		if c.stack[i] == r.binder {
			return fmt.Sprintf("^%d.%d", len(c.stack)-1-i, r.idx)
		}
	}
	return "'static"
}

func (c *tidCanon) resolveLt(lt string, elision *tidBinder, isInput bool) string {
	var ref tidLtRef
	if lt == "" || lt == "'_" {
		if elision != nil {
			if isInput {
				idx := elision.next
				elision.next++
				ref = tidLtRef{binder: elision, idx: idx}
				elision.inputs = append(elision.inputs, ref)
				return c.formatRef(ref)
			}
			if len(elision.inputs) == 1 {
				return c.formatRef(elision.inputs[0])
			}
		}
		return "'static"
	}
	if lt == "'static" {
		ref = tidLtRef{isStatic: true}
	} else {
		found := false
		for i := len(c.stack) - 1; i >= 0; i-- {
			b := c.stack[i]
			if idx, ok := b.bound[lt]; ok {
				if idx < 0 {
					idx = b.next
					b.next++
					b.bound[lt] = idx
				}
				ref = tidLtRef{binder: b, idx: idx}
				found = true
				break
			}
		}
		if !found {
			ref = tidLtRef{isStatic: true}
		}
	}
	if elision != nil && isInput {
		elision.inputs = append(elision.inputs, ref)
	}
	return c.formatRef(ref)
}

func defLifetimeCount(d *TypeDef) int {
	if d == nil || d.Item == nil {
		return 0
	}
	var g *syntax.Generics
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		g = &it.Generics
	case *syntax.EnumItem:
		g = &it.Generics
	case *syntax.TypeAliasItem:
		g = &it.Generics
	default:
		return 0
	}
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			n++
		}
	}
	return n
}

func (c *tidCanon) pushBinder(forLts []string) *tidBinder {
	b := &tidBinder{bound: make(map[string]int, len(forLts))}
	for _, lt := range forLts {
		b.bound[lt] = -1
	}
	c.stack = append(c.stack, b)
	return b
}

func (c *tidCanon) popBinder() {
	c.stack = c.stack[:len(c.stack)-1]
}

func (c *tidCanon) render(t *Ty, elision *tidBinder, isInput bool) string {
	if t == nil {
		return "_"
	}
	if t.Closure != nil {
		return fmt.Sprintf("closure@%p", t.Closure)
	}
	switch t.K {
	case TyParam:
		return t.Name
	case TyInfer:
		return "_"
	case TyNever:
		return "!"
	case TyDyn:
		b := c.pushBinder(t.ForLifetimes)
		defer c.popBinder()
		var names []string
		for i, tr := range t.Traits {
			name := typePathPrefix(tr.Mod) + tr.Name
			if i == 0 {
				if len(t.Args) > 0 || t.Assoc["Output"] != nil {
					var ins []string
					for _, a := range t.Args {
						ins = append(ins, c.render(a, b, true))
					}
					out := "()"
					if o := t.Assoc["Output"]; o != nil {
						out = c.render(o, b, false)
					}
					name += "(" + strings.Join(ins, ", ") + ")->" + out
				} else if len(t.Lifetimes) > 0 || len(t.TraitArgs) > 0 {
					var parts []string
					for _, lt := range t.Lifetimes {
						parts = append(parts, c.resolveLt(lt, nil, false))
					}
					for _, a := range t.TraitArgs {
						parts = append(parts, c.render(a, nil, false))
					}
					name += "<" + strings.Join(parts, ", ") + ">"
				}
			}
			names = append(names, name)
		}
		return "dyn " + strings.Join(names, " + ")
	}
	d := t.Def
	switch d {
	case refDef:
		lt := ""
		if len(t.Lifetimes) > 0 {
			lt = t.Lifetimes[0]
		}
		lts := c.resolveLt(lt, elision, isInput)
		if t.Mut {
			return "&" + lts + " mut " + c.render(t.arg(0), elision, isInput)
		}
		return "&" + lts + " " + c.render(t.arg(0), elision, isInput)
	case ptrDef:
		if t.Mut {
			return "*mut " + c.render(t.arg(0), elision, isInput)
		}
		return "*const " + c.render(t.arg(0), elision, isInput)
	case sliceDef:
		return "[" + c.render(t.arg(0), elision, isInput) + "]"
	case arrayDef:
		return "[" + c.render(t.arg(0), elision, isInput) + "; " + itoa(t.Len) + "]"
	case tupleDef:
		var parts []string
		for _, a := range t.Args {
			parts = append(parts, c.render(a, elision, isInput))
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case fnPtrDef:
		b := c.pushBinder(t.ForLifetimes)
		defer c.popBinder()
		var ins []string
		for _, a := range t.Args {
			ins = append(ins, c.render(a, b, true))
		}
		out := "()"
		if o := t.Assoc["Output"]; o != nil {
			out = c.render(o, b, false)
		}
		return "fn(" + strings.Join(ins, ", ") + ")->" + out
	}
	name := d.Name
	if d.Kind != TDPrim {
		name = stdTypePath(d) + d.Name
	}
	nLt := len(t.Lifetimes)
	if nDefLt := defLifetimeCount(d); nDefLt > nLt {
		nLt = nDefLt
	}
	if nLt == 0 && len(t.Args) == 0 {
		return name
	}
	var parts []string
	for i := 0; i < nLt; i++ {
		lt := ""
		if i < len(t.Lifetimes) {
			lt = t.Lifetimes[i]
		}
		parts = append(parts, c.resolveLt(lt, elision, isInput))
	}
	for _, a := range t.Args {
		parts = append(parts, c.render(a, elision, isInput))
	}
	return name + "<" + strings.Join(parts, ", ") + ">"
}

func init() {
	freeFns["std::any::type_name"] = func(in *Interp, args []Value, want *Ty) Value {
		return strV(rustTypeName(in.tyArg(0, nil)))
	}
	freeFns["std::any::type_name_of_val"] = func(in *Interp, args []Value, want *Ty) Value {
		return strV(rustTypeName(in.valueTy(deref(args[0]))))
	}
	assocFns("TypeId", map[string]NativeFn{
		"of": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&TypeID{name: typeIdName(in.tyArg(0, nil))})
		},
	})

	// std::iter free functions
	freeFns["std::iter::once"] = func(in *Interp, args []Value, want *Ty) Value {
		return iterV(newSliceIter([]Value{args[0]}, iterValue))
	}
	freeFns["std::iter::once_with"] = func(in *Interp, args []Value, want *Ty) Value {
		f, done := args[0], false
		return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			if done {
				return Value{}, false
			}
			done = true
			return in.callValue(f, nil, want, syntax.Pos{}), true
		}})
	}
	freeFns["std::iter::empty"] = func(in *Interp, args []Value, want *Ty) Value {
		return iterV(newSliceIter(nil, iterValue))
	}
	freeFns["std::iter::repeat"] = func(in *Interp, args []Value, want *Ty) Value {
		return iterV(&repeatIter{v: args[0]})
	}
	freeFns["std::iter::repeat_n"] = func(in *Interp, args []Value, want *Ty) Value {
		v, n := args[0], args[1].Int()
		items := make([]Value, n)
		for i := range items {
			items[i] = in.cloneValue(v, syntax.Pos{})
		}
		return iterV(newSliceIter(items, iterValue))
	}
	freeFns["std::iter::repeat_with"] = func(in *Interp, args []Value, want *Ty) Value {
		f := args[0]
		return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			return in.callValue(f, nil, want, syntax.Pos{}), true
		}})
	}
	freeFns["std::iter::from_fn"] = func(in *Interp, args []Value, want *Ty) Value {
		f := args[0]
		return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			var w *Ty
			if want != nil {
				w = defTy(optionDef, want)
			}
			return isSome(in.callValue(f, nil, w, syntax.Pos{}))
		}})
	}
	// `array::from_fn(|i| ..)`: N calls in index order; N and the element
	// type come from the wanted `[T; N]` or the turbofish `from_fn::<T, N, _>`.
	freeFns["std::array::from_fn"] = func(in *Interp, args []Value, want *Ty) Value {
		n, elem := -1, (*Ty)(nil)
		if want.known() && want.Def == arrayDef && want.Len >= 0 {
			n, elem = want.Len, want.arg(0)
		}
		if n < 0 {
			fail(syntax.Pos{}, "type annotations needed for `[_; _]`")
		}
		items := make([]Value, n)
		for i := range items {
			items[i] = in.callValue(args[0], []Value{usizeV(i)}, elem, syntax.Pos{})
			if in.ctl != ctlNone {
				return unitV
			}
		}
		return arrayV(items)
	}
	freeFns["std::iter::successors"] = func(in *Interp, args []Value, want *Ty) Value {
		next, ok := isSome(args[0])
		f := args[1]
		return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
			if !ok {
				return Value{}, false
			}
			cur := next
			next, ok = isSome(in.callValue(f, []Value{refTo(cur)}, nil, syntax.Pos{}))
			return cur, true
		}})
	}
	freeFns["std::iter::zip"] = func(in *Interp, args []Value, want *Ty) Value {
		return iterV(&zipIter{a: in.intoIter(args[0], syntax.Pos{}), b: in.intoIter(args[1], syntax.Pos{})})
	}

	assocFns("Box", map[string]NativeFn{
		"from": func(in *Interp, args []Value, want *Ty) Value {
			if !want.known() || want.Def != boxDef {
				want = defTy(boxDef, inferTy)
			}
			return in.convertFrom(args[0], want, syntax.Pos{})
		},
	})

	// std::process::ExitCode
	assocConstTables["ExitCode"] = func() map[string]Value {
		return map[string]Value{
			"SUCCESS": nativeV(&ExitCode{Code: 0}),
			"FAILURE": nativeV(&ExitCode{Code: 1}),
		}
	}
	assocFns("ExitCode", map[string]NativeFn{
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&ExitCode{Code: int(uint8(args[0].Int64()))})
		},
	})

	// std::path::Path / PathBuf (paths as strings)
	pathNew := func(in *Interp, args []Value, want *Ty) Value {
		return nativeV(&PathObj{S: deref(args[0]).Str(), owned: false})
	}
	assocFns("Path", map[string]NativeFn{"new": pathNew})
	assocFns("PathBuf", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&PathObj{owned: true}) },
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&PathObj{S: deref(args[0]).Str(), owned: true})
		},
	})
	pathMethods := map[string]NativeMethod{
		"to_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(strV(recv.R.(*PathObj).S))
		},
		"to_string_lossy": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(recv.R.(*PathObj).S)
		},
		"display": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return *recv },
		"to_path_buf": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&PathObj{S: recv.R.(*PathObj).S, owned: true})
		},
		"as_path": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&PathObj{S: recv.R.(*PathObj).S})
		},
		"join": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&PathObj{S: joinPath(recv.R.(*PathObj).S, pathArg(args[0])), owned: true})
		},
		"push": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*PathObj)
			p.S = joinPath(p.S, pathArg(args[0]))
			return unitV
		},
		"file_name": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pathNamePart(recv.R.(*PathObj).S, 0)
		},
		"file_stem": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pathNamePart(recv.R.(*PathObj).S, 1)
		},
		"extension": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return pathNamePart(recv.R.(*PathObj).S, 2)
		},
		"parent": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*PathObj).S
			s, _, kind := pathLast(p)
			if kind == 0 {
				return noneV()
			}
			m := s
			for {
				for m > 0 && p[m-1] == '/' {
					m--
				}
				if m == 0 {
					break
				}
				st := strings.LastIndexByte(p[:m], '/') + 1
				if m-st == 1 && p[st] == '.' && st > 0 {
					m = st
					continue
				}
				break
			}
			if m == 0 && strings.HasPrefix(p, "/") {
				m = 1
			}
			return someV(nativeV(&PathObj{S: p[:m]}))
		},
		"is_absolute": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(strings.HasPrefix(recv.R.(*PathObj).S, "/"))
		},
	}
	methods("Path", pathMethods)
	methods("PathBuf", pathMethods)

	cstrBytes := func(recv *Value, nul bool) Value {
		s := recv.R.(*CStrObj).S
		if nul {
			s += "\x00"
		}
		return sliceV(strBytesList(s), false)
	}
	methods("CStr", map[string]NativeMethod{
		"to_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return cstrBytes(recv, false)
		},
		"to_bytes_with_nul": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return cstrBytes(recv, true)
		},
		"count_bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return usizeV(len(recv.R.(*CStrObj).S))
		},
		"as_ptr": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			// c_char (i8) data with its nul terminator.
			s := recv.R.(*CStrObj).S
			e := make([]Value, len(s)+1)
			for i := range e {
				var b byte
				if i < len(s) {
					b = s[i]
				}
				e[i] = Value{T: VInt, K: uint8(I8), N: uint64(int64(int8(b)))}
			}
			return in.elemPtr(&List{E: e, Elem: defTy(intDefs[I8])}, 0)
		},
		"is_empty": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*CStrObj).S == "")
		},
		"to_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s := recv.R.(*CStrObj).S
			if !utf8.ValidString(s) {
				return errV2(nativeV(&Utf8Error{}))
			}
			return okV(strV(s))
		},
		"to_string_lossy": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return stringV(strings.ToValidUTF8(recv.R.(*CStrObj).S, "\uFFFD"))
		},
	})

	// std::panic::Location
	assocFns("Location", map[string]NativeFn{
		"caller": func(in *Interp, args []Value, want *Ty) Value {
			return refTo(nativeV(&LocationObj{File: in.g.file, Pos: in.callerPos(in.callPos)}))
		},
	})
	methods("Location", map[string]NativeMethod{
		"file": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return strV(recv.R.(*LocationObj).File)
		},
		"file_as_c_str": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(nativeV(&CStrObj{S: recv.R.(*LocationObj).File}))
		},
		"line": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*LocationObj).Pos.Line))
		},
		"column": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*LocationObj).Pos.Col))
		},
	})
}

// LocationObj is a std::panic::Location.
type LocationObj struct {
	File string
	Pos  syntax.Pos
}

func (*LocationObj) TypeName() string { return "Location" }

func (l *LocationObj) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fmt.Fprintf(sb, "%s:%d:%d", l.File, l.Pos.Line, l.Pos.Col)
}

func (l *LocationObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	fmt.Fprintf(sb, "Location { file: %q, line: %d, col: %d }", l.File, l.Pos.Line, l.Pos.Col)
}

func pathArg(v Value) string {
	v = deref(v)
	if p, ok := v.R.(*PathObj); ok && v.T == VNative {
		return p.S
	}
	return v.Str()
}

func joinPath(a, b string) string {
	if strings.HasPrefix(b, "/") || a == "" {
		return b
	}
	if strings.HasSuffix(a, "/") {
		return a + b
	}
	return a + "/" + b
}

// ExitCode is std::process::ExitCode.
type ExitCode struct{ Code int }

func (*ExitCode) TypeName() string { return "ExitCode" }

func (e *ExitCode) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("ExitCode(unix_exit_status(" + itoa(e.Code) + "))")
}

// PathObj is a std::path::Path (owned=false) or PathBuf.
type PathObj struct {
	S     string
	owned bool
}

func (p *PathObj) TypeName() string {
	if p.owned {
		return "PathBuf"
	}
	return "Path"
}

func (p *PathObj) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	pad(sb, p.S, st, '<')
}

func (p *PathObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(quoteStr(p.S))
}

func (p *PathObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	other = deref(other)
	if o, ok := other.R.(*PathObj); ok && other.T == VNative {
		return p.S == o.S, true
	}
	if isStrLike(other) {
		return p.S == other.Str(), true
	}
	return false, true
}

func (p *PathObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	return strings.Compare(p.S, pathArg(other)), true
}

func (p *PathObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("path:")
	sb.WriteString(p.S)
}

func (p *PathObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&PathObj{S: p.S, owned: p.owned})
}

// pathLast finds the last component of the Unix path p as p[s:e], after
// dropping trailing separators and "." components (a leading "." is
// CurDir). kind: 0 empty or root, 1 Normal, 2 CurDir, 3 ParentDir.
func pathLast(p string) (s, e, kind int) {
	n := len(p)
	for {
		for n > 0 && p[n-1] == '/' {
			n--
		}
		if n == 0 {
			return 0, 0, 0
		}
		st := strings.LastIndexByte(p[:n], '/') + 1
		switch p[st:n] {
		case ".":
			if st == 0 {
				return st, n, 2
			}
			n = st
			continue
		case "..":
			return st, n, 3
		}
		return st, n, 1
	}
}

// pathNamePart is Path::file_name / file_stem / extension (which 0, 1, 2).
func pathNamePart(p string, which int) Value {
	s, e, kind := pathLast(p)
	if kind != 1 {
		return noneV()
	}
	name := p[s:e]
	if which == 0 {
		return someV(strV(name))
	}
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		if which == 1 {
			return someV(strV(name))
		}
		return noneV()
	}
	if which == 1 {
		return someV(strV(name[:dot]))
	}
	return someV(strV(name[dot+1:]))
}
