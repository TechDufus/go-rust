package interp

import (
	_ "embed"
	"strings"
	"sync"

	"github.com/TechDufus/go-rust/syntax"
)

//go:embed prelude.rs
var preludeSrc string

//go:embed prelude_native.rs
var preludeNativeSrc string

//go:embed prelude_io.rs
var preludeIoSrc string

// Primitive and runtime-native type definitions. They are recreated for
// every program run (runs are serialized by runMu).
var (
	intDefs  [13]*TypeDef
	f32Def   *TypeDef
	f64Def   *TypeDef
	boolDef  *TypeDef
	charDef  *TypeDef
	strDef   *TypeDef
	tupleDef *TypeDef
	arrayDef *TypeDef
	sliceDef *TypeDef
	refDef   *TypeDef
	ptrDef   *TypeDef
	fnPtrDef *TypeDef

	stringDef *TypeDef
	vecDef    *TypeDef
	boxDef    *TypeDef

	// Defined in prelude.rs
	optionDef      *TypeDef
	resultDef      *TypeDef
	orderingDef    *TypeDef
	controlFlowDef *TypeDef

	nativeDefs = map[string]*TypeDef{}

	usizeTy  *Ty
	boolTy   *Ty
	unitTy   *Ty
	strTy    *Ty
	stringTy *Ty
)

var runMu sync.Mutex

// nativeMethodTable maps a type to its runtime-provided methods.
var (
	nativeMethods     = map[*TypeDef]map[string]NativeMethod{}
	nativeAssocFns    = map[*TypeDef]map[string]NativeFn{}
	nativeAssocConsts = map[*TypeDef]map[string]Value{}
)

// methodTables are registered once; they are keyed by type name so they
// survive the per-run recreation of TypeDefs.
var (
	methodTables     = map[string]map[string]NativeMethod{}
	assocFnTables    = map[string]map[string]NativeFn{}
	assocConstTables = map[string]func() map[string]Value{}
	freeFns          = map[string]NativeFn{} // "std::mem::swap" -> fn
	freeConsts       = map[string]func() Value{}
)

func methods(typeName string, m map[string]NativeMethod) {
	t := methodTables[typeName]
	if t == nil {
		t = map[string]NativeMethod{}
		methodTables[typeName] = t
	}
	for k, v := range m {
		t[k] = v
	}
}

func assocFns(typeName string, m map[string]NativeFn) {
	t := assocFnTables[typeName]
	if t == nil {
		t = map[string]NativeFn{}
		assocFnTables[typeName] = t
	}
	for k, v := range m {
		t[k] = v
	}
}

func newPrim(name string) *TypeDef {
	return &TypeDef{Name: name, Path: name, Kind: TDPrim}
}

func newNative(name, path string, generics ...string) *TypeDef {
	d := &TypeDef{Name: name, Path: name, Kind: TDNative, Generics: generics}
	_ = path
	nativeDefs[name] = d
	return d
}

// nativeTypeSpecs lists runtime-native types and the std module they live in.
var nativeTypeSpecs = []struct {
	mod, name string
	generics  []string
}{
	{"string", "String", nil},
	{"vec", "Vec", []string{"T"}},
	{"vec", "IntoIter", []string{"T"}},
	{"boxed", "Box", []string{"T"}},
	{"collections", "HashMap", []string{"K", "V"}},
	{"collections", "HashSet", []string{"T"}},
	{"collections", "BTreeMap", []string{"K", "V"}},
	{"collections", "BTreeSet", []string{"T"}},
	{"collections", "VecDeque", []string{"T"}},
	{"collections", "BinaryHeap", []string{"T"}},
	{"collections", "LinkedList", []string{"T"}},
	{"collections::hash_map", "OccupiedEntry", []string{"K", "V"}},
	{"collections::hash_map", "VacantEntry", []string{"K", "V"}},
	{"collections::binary_heap", "PeekMut", []string{"T"}},
	{"rc", "Rc", []string{"T"}},
	{"rc", "Weak", []string{"T"}},
	{"sync", "Arc", []string{"T"}},
	{"sync", "Mutex", []string{"T"}},
	{"sync", "RwLock", []string{"T"}},
	{"sync", "MutexGuard", []string{"T"}},
	{"sync", "Condvar", nil},
	{"sync", "Once", nil},
	{"sync", "Barrier", nil},
	{"sync", "LazyLock", []string{"T"}},
	{"sync::atomic", "AtomicUsize", nil},
	{"sync::atomic", "AtomicIsize", nil},
	{"sync::atomic", "AtomicU64", nil},
	{"sync::atomic", "AtomicI64", nil},
	{"sync::atomic", "AtomicU32", nil},
	{"sync::atomic", "AtomicI32", nil},
	{"sync::atomic", "AtomicU16", nil},
	{"sync::atomic", "AtomicI16", nil},
	{"sync::atomic", "AtomicU8", nil},
	{"sync::atomic", "AtomicI8", nil},
	{"sync::atomic", "AtomicBool", nil},
	{"sync::atomic", "AtomicPtr", []string{"T"}},
	{"sync::mpsc", "Sender", []string{"T"}},
	{"sync::mpsc", "SyncSender", []string{"T"}},
	{"sync::mpsc", "Receiver", []string{"T"}},
	{"cell", "RefCell", []string{"T"}},
	{"cell", "Cell", []string{"T"}},
	{"cell", "OnceCell", []string{"T"}},
	{"cell", "Ref", []string{"T"}},
	{"cell", "RefMut", []string{"T"}},
	{"fmt", "Formatter", nil},
	{"fmt", "Arguments", nil},
	{"fmt", "DebugStruct", nil},
	{"fmt", "DebugTuple", nil},
	{"fmt", "DebugList", nil},
	{"fmt", "DebugSet", nil},
	{"fmt", "DebugMap", nil},
	{"io", "Stdin", nil},
	{"io", "Stdout", nil},
	{"io", "Stderr", nil},
	{"io", "StdinLock", nil},
	{"io", "StdoutLock", nil},
	{"io", "BufReader", []string{"R"}},
	{"io", "BufWriter", []string{"W"}},
	{"io", "Lines", []string{"B"}},
	{"io", "Error", nil},
	{"thread", "JoinHandle", []string{"T"}},
	{"thread", "LocalKey", []string{"T"}},
	{"time", "Instant", nil},
	{"time", "Duration", nil},
	{"time", "SystemTime", nil},
	{"iter", "Iter", []string{"T"}},
	{"hash", "DefaultHasher", nil},
	{"hash", "SipHasher", nil},
	{"collections::hash_map", "DefaultHasher", nil},
	{"hash", "RandomState", nil},
	{"collections::hash_map", "RandomState", nil},
	{"ffi", "CString", nil},
	{"ffi", "CStr", nil},
	{"ffi", "OsString", nil},
	{"ffi", "OsStr", nil},
	{"num", "Wrapping", []string{"T"}},
	{"num", "Saturating", []string{"T"}},
	{"any", "TypeId", nil},
	{"pin", "Pin", []string{"T"}},
	{"future", "Future", nil},
	{"path", "Path", nil},
	{"path", "PathBuf", nil},
	{"fs", "File", nil},
	{"process", "Command", nil},
	{"process", "ExitCode", nil},
	{"panic", "Location", nil},
	{"ffi", "VaList", nil},
	{"num", "ParseIntError", nil},
	{"num", "ParseFloatError", nil},
	{"str", "Utf8Error", nil},
	{"str", "ParseBoolError", nil},
	{"char", "ParseCharError", nil},
	{"char", "CharTryFromError", nil},
	{"string", "FromUtf8Error", nil},
}

// initDefs creates fresh primitive and native type definitions.
func initDefs() {
	nativeDefs = map[string]*TypeDef{}
	for k := I8; k <= Usize; k++ {
		d := newPrim(k.String())
		d.IntK = k
		intDefs[k] = d
	}
	intDefs[IUnk] = nil
	f32Def = newPrim("f32")
	f32Def.FloatK = F32
	f64Def = newPrim("f64")
	f64Def.FloatK = F64
	boolDef = newPrim("bool")
	charDef = newPrim("char")
	strDef = newPrim("str")
	tupleDef = newPrim("()")
	arrayDef = newPrim("array")
	sliceDef = newPrim("slice")
	refDef = newPrim("&")
	ptrDef = newPrim("*const")
	fnPtrDef = newPrim("fn")
	for _, s := range nativeTypeSpecs {
		if nativeDefs[s.name] == nil {
			newNative(s.name, s.mod, s.generics...)
		}
	}
	stringDef = nativeDefs["String"]
	vecDef = nativeDefs["Vec"]
	boxDef = nativeDefs["Box"]

	usizeTy = defTy(intDefs[Usize])
	boolTy = defTy(boolDef)
	unitTy = defTy(tupleDef)
	strTy = defTy(refDef, defTy(strDef))
	stringTy = defTy(stringDef)

	nativeMethods = map[*TypeDef]map[string]NativeMethod{}
	nativeAssocFns = map[*TypeDef]map[string]NativeFn{}
	nativeAssocConsts = map[*TypeDef]map[string]Value{}
	attach := func(d *TypeDef, names ...string) {
		for _, n := range names {
			if t := methodTables[n]; t != nil {
				if nativeMethods[d] == nil {
					nativeMethods[d] = map[string]NativeMethod{}
				}
				for k, v := range t {
					if _, exists := nativeMethods[d][k]; !exists {
						nativeMethods[d][k] = v
					}
				}
			}
			if t := assocFnTables[n]; t != nil {
				if nativeAssocFns[d] == nil {
					nativeAssocFns[d] = map[string]NativeFn{}
				}
				for k, v := range t {
					if _, exists := nativeAssocFns[d][k]; !exists {
						nativeAssocFns[d][k] = v
					}
				}
			}
			if mk := assocConstTables[n]; mk != nil {
				if nativeAssocConsts[d] == nil {
					nativeAssocConsts[d] = map[string]Value{}
				}
				for k, v := range mk() {
					nativeAssocConsts[d][k] = v
				}
			}
		}
	}
	for k := I8; k <= Usize; k++ {
		attach(intDefs[k], k.String(), "int")
	}
	attach(f32Def, "f32", "float")
	attach(f64Def, "f64", "float")
	attach(boolDef, "bool")
	attach(charDef, "char")
	attach(strDef, "str")
	attach(stringDef, "String", "str")
	attach(vecDef, "Vec", "slice")
	attach(arrayDef, "array", "slice")
	attach(sliceDef, "slice")
	attach(tupleDef, "tuple")
	attach(fnPtrDef, "fn")
	attach(refDef, "ref")
	attach(ptrDef, "ptr")
	attach(nativeDefs["OsString"], "String", "str")
	attach(nativeDefs["OsStr"], "str")
	for name, d := range nativeDefs {
		if d != stringDef && d != vecDef && name != "OsString" && name != "OsStr" {
			attach(d, name)
		}
	}
}

func nativeMethodFor(def *TypeDef, name string) NativeMethod {
	if t := nativeMethods[def]; t != nil {
		return t[name]
	}
	return nil
}

func nativeAssocFn(def *TypeDef, name string) NativeFn {
	if t := nativeAssocFns[def]; t != nil {
		if f := t[name]; f != nil {
			return f
		}
	}
	if _, ok := nativeAssocConsts[def][name]; ok {
		v := nativeAssocConsts[def][name]
		return func(in *Interp, args []Value, want *Ty) Value { return v }
	}
	return nil
}

func nativeAssocConst(def *TypeDef, name string) (Value, bool) {
	if t := nativeAssocConsts[def]; t != nil {
		v, ok := t[name]
		return v, ok
	}
	return Value{}, false
}

// nativeAssocType resolves associated types of runtime types
// (e.g. <Vec<T> as IntoIterator>::Item, <String as Deref>::Target).
func nativeAssocType(t *Ty, name string) *Ty {
	switch name {
	case "Item":
		switch t.Def {
		case vecDef, arrayDef, sliceDef:
			return t.arg(0)
		}
		if t.Def.Kind == TDNative && len(t.Args) > 0 {
			return t.arg(0)
		}
	case "Output":
		if t.Assoc != nil {
			return t.Assoc["Output"]
		}
		return t
	case "Target":
		switch t.Def {
		case stringDef:
			return defTy(strDef)
		case vecDef:
			return defTy(sliceDef, t.arg(0))
		}
		return t.arg(0)
	case "Err":
		return defTy(nativeDefs["ParseIntError"])
	}
	return nil
}

// builtinImplements reports std trait implementations of runtime types.
func builtinImplements(t *Ty, trait string) bool {
	d := t.Def
	switch trait {
	case "Copy":
		if d.Kind == TDPrim {
			return d != strDef && d != sliceDef && !(d == refDef && t.Mut)
		}
		return false
	case "Clone", "Debug", "PartialEq", "Eq", "PartialOrd", "Ord", "Hash", "Default", "Send", "Sync", "Sized", "Unpin", "Any":
		return true
	case "Display", "ToString":
		return d.IntK != IUnk || d.FloatK != 0 || d == boolDef || d == charDef || d == strDef || d == stringDef ||
			(d == refDef && t.arg(0).known() && builtinImplements(t.arg(0), trait)) ||
			(d == boxDef && t.arg(0).known() && builtinImplements(t.arg(0), trait))
	case "Iterator":
		if d == rangeDefs["Range"] || d == rangeDefs["RangeInclusive"] || d == rangeDefs["RangeFrom"] {
			return true
		}
		return d.Kind == TDNative && strings.HasSuffix(d.Name, "Iter")
	case "IntoIterator":
		return d == vecDef || d == arrayDef || d == sliceDef || d.Kind == TDNative
	case "Fn", "FnMut", "FnOnce":
		return d == fnPtrDef
	case "Error":
		return d.Name == "ParseIntError" || d.Name == "ParseFloatError" || d.Name == "Error"
	}
	if d.IntK != IUnk || d.FloatK != 0 {
		switch trait {
		case "Add", "Sub", "Mul", "Div", "Rem", "Neg", "AddAssign", "SubAssign", "MulAssign", "DivAssign", "RemAssign", "Sum", "Product", "FromStr", "From", "Into":
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// std loading

// loadStd parses the Rust-source prelude and installs runtime natives.
func (in *Interp) loadStd() error {
	initDefs()
	f, err := syntax.ParseFile("<std>", preludeSrc+"\n"+preludeNativeSrc+"\n"+preludeIoSrc, syntax.Edition2021)
	if err != nil {
		return err
	}
	in.g.std = &Crate{Name: "std"}
	c, err := in.loadCrate("std", f, "")
	if err != nil {
		return err
	}
	in.g.std = c
	root := c.Root
	// builtin macros
	for _, name := range builtinMacroNames {
		root.Macros[name] = &MacroDef{Name: name, builtin: name, mod: root}
	}
	// native types into their modules
	for _, s := range nativeTypeSpecs {
		m := in.stdModule(s.mod)
		d := nativeDefs[s.name]
		if _, exists := m.Types[s.name]; !exists {
			m.Types[s.name] = d
		}
		d.Mod = m
		d.Path = s.name
	}
	// primitive modules (std::i32::MAX, std::f64::consts::PI)
	for name, mk := range primNames {
		m := in.stdModule(name)
		d := mk()
		if t := nativeAssocConsts[d]; t != nil {
			for k, v := range t {
				m.Values[k] = &nativeConst{V: v}
			}
		}
	}
	for path, fn := range freeFns {
		i := strings.LastIndex(path, "::")
		m := in.stdModule(strings.TrimPrefix(path[:i], "std::"))
		m.Values[path[i+2:]] = &nativeFnEntity{Name: path[i+2:], Path: path, Fn: fn}
	}
	for path, mk := range freeConsts {
		i := strings.LastIndex(path, "::")
		m := in.stdModule(strings.TrimPrefix(path[:i], "std::"))
		m.Values[path[i+2:]] = &nativeConst{V: mk()}
	}
	optionDef = in.stdType("option", "Option")
	resultDef = in.stdType("result", "Result")
	orderingDef = in.stdType("cmp", "Ordering")
	controlFlowDef = in.stdType("ops", "ControlFlow")
	in.g.prelude = in.stdModule("prelude::v1")
	in.initRanges()
	in.g.iteratorTrait, _ = in.stdModule("iter").Types["Iterator"].(*TraitDef)
	in.finishModules(root)
	return nil
}

func (in *Interp) stdModule(path string) *Module {
	m := in.g.std.Root
	path = strings.TrimPrefix(path, "std::")
	if path == "" || path == "std" {
		return m
	}
	for _, seg := range strings.Split(path, "::") {
		next, ok := m.Types[seg].(*Module)
		if !ok {
			next = newModule(seg, m, m.Crate)
			m.Types[seg] = next
		}
		m = next
	}
	return m
}

func (in *Interp) stdType(mod, name string) *TypeDef {
	d, ok := in.stdModule(mod).Types[name].(*TypeDef)
	if !ok {
		panic("prelude.rs is missing " + mod + "::" + name)
	}
	return d
}

// ---------------------------------------------------------------------------
// Common value constructors for std enums

func someV(v Value) Value {
	return Value{T: VEnum, R: &Enum{Def: optionDef, V: 1, F: []Value{v}}}
}

func noneV() Value { return Value{T: VEnum, R: optionDef.Variants[0].unit} }

func okV(v Value) Value {
	return Value{T: VEnum, R: &Enum{Def: resultDef, V: 0, F: []Value{v}}}
}

func errV2(v Value) Value {
	return Value{T: VEnum, R: &Enum{Def: resultDef, V: 1, F: []Value{v}}}
}

func optV(v Value, ok bool) Value {
	if ok {
		return someV(v)
	}
	return noneV()
}

func orderingV(c int) Value {
	switch {
	case c < 0:
		return Value{T: VEnum, R: orderingDef.Variants[0].unit}
	case c > 0:
		return Value{T: VEnum, R: orderingDef.Variants[2].unit}
	}
	return Value{T: VEnum, R: orderingDef.Variants[1].unit}
}

func orderingToInt(v Value) int {
	v = unwrapRefs(v)
	return int(v.Enum().Def.Variants[v.Enum().V].Disc)
}

// isSome reports whether v is Some(_), returning the payload.
func isSome(v Value) (Value, bool) {
	v = unwrapRefs(v)
	en := v.Enum()
	if en.V == 1 {
		return en.F[0], true
	}
	return Value{}, false
}
