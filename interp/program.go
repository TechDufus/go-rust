package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// TypeDefKind classifies nominal types.
type TypeDefKind uint8

const (
	TDStruct TypeDefKind = iota
	TDEnum
	TDUnion
	TDPrim   // i32, str, [T], (..), &T, fn, ...
	TDNative // String, Vec, HashMap, Rc, ...
)

// FieldDef describes a struct or variant field.
type FieldDef struct {
	Name    string
	Type    syntax.Type
	Default syntax.Expr
	Private bool // no `pub`: visible only inside the defining module tree
}

// within reports whether m is mod or one of its descendants.
func (m *Module) within(mod *Module) bool {
	for ; m != nil; m = m.Parent {
		if m == mod {
			return true
		}
	}
	return false
}

// VisibleFrom reports whether an item private to module def (declared without
// `pub`) is visible from module from: from is def or one of its descendants.
func VisibleFrom(def, from *Module) bool {
	if def == nil || from == nil {
		return true
	}
	return realModule(from).within(realModule(def))
}

// VariantDef describes one enum variant.
type VariantDef struct {
	Def      *TypeDef
	Name     string
	Idx      int
	Kind     syntax.StructKind
	Fields   []FieldDef
	FieldIdx map[string]int
	Disc     int64
	// discExpr is an explicit discriminant awaiting evaluation (it may name
	// items or variants declared later); see discOf for discState.
	discExpr  syntax.Expr
	discState uint8
	// discPanic is the Rust panic raised evaluating discExpr while loading
	// for `gorust check`, reported by the checker as E0080.
	discPanic *RustPanic
	unit      *Enum // shared value for unit variants
}

// TypeDef is a nominal type: user ADTs, primitives and runtime natives.
type TypeDef struct {
	Name     string
	Path     string
	Kind     TypeDefKind
	Generics []string
	Mod      *Module
	Item     syntax.Item

	// structs and unions
	SKind    syntax.StructKind
	Fields   []FieldDef
	FieldIdx map[string]int

	// enums
	Variants   []*VariantDef
	VariantIdx map[string]int
	ReprInt    IntKind

	Derives map[string]bool
	// hasRefImpls is set when an impl's self type is a reference to this
	// type (`impl Tr for &Foo`), enabling reference-level method lookup.
	hasRefImpls bool
	// hasUnresolvedTraitImpl is set when a trait impl for this type could not
	// resolve its trait path (e.g. `BufRead`, `AsRawFd`, `Deref` from an
	// unloaded module), so checkers avoid assuming the type lacks methods.
	hasUnresolvedTraitImpl bool
	hasDerefImpl           bool
	Impls                  []*Impl

	// Primitive identity
	IntK   IntKind
	FloatK uint8

	isCopy      int8 // 0 unknown, 1 yes, -1 no
	hasDrop     int8 // 0 unknown, 1 yes, -1 no
	methodCache map[string]*methodRef
	plainTy     *Ty
}

func (d *TypeDef) String() string { return d.Name }

// plain returns a shared argument-less type for d. Callers must not mutate it.
func (d *TypeDef) plain() *Ty {
	if d.plainTy == nil {
		d.plainTy = &Ty{K: TyDef, Def: d}
	}
	return d.plainTy
}

// Impl is an `impl` block.
type Impl struct {
	Item         *syntax.ImplItem
	Mod          *Module
	Params       []string
	Trait        *TraitDef
	TraitPath    *syntax.Path
	SelfAST      syntax.Type
	SelfDef      *TypeDef // nil when the self type is a generic parameter (blanket impl)
	Fns          map[string]*FnDef
	Consts       map[string]*syntax.ConstItem
	Types        map[string]syntax.Type
	constVals    map[string]*Value
	constEvaling map[string]bool
}

// TraitDef is a trait declaration.
type TraitDef struct {
	Name   string
	Path   string
	Item   *syntax.TraitItem
	Mod    *Module
	Params []string
	Fns    map[string]*FnDef
	Consts map[string]*syntax.ConstItem
	Types  map[string]*syntax.TypeAliasItem
	Supers []*TraitDef
	Impls  []*Impl
	// impls on `dyn Trait` (inherent methods of trait objects)
	dynImpls       []*Impl
	supersResolved bool
}

// FnDef is a function item, method, or trait method declaration.
type FnDef struct {
	Name  string
	Item  *syntax.FnItem
	Mod   *Module
	Impl  *Impl
	Trait *TraitDef
	track int8 // #[track_caller]: 0 unknown, 1 no, 2 yes
	// Foreign marks a declaration in an `extern` block (unsafe to call
	// unless declared `safe fn`).
	Foreign bool
}

func (f *FnDef) HasSelf() bool { return f.Item.Sig.SelfParam != nil }

// trackCaller reports whether f is #[track_caller], directly or through
// the trait method declaration it implements. std functions count as
// tracked: like the real std's panicking APIs (unwrap, expect, indexing),
// they report their caller's location.
func (f *FnDef) trackCaller() bool {
	if f.track == 0 {
		f.track = 1
		if hasTrackCaller(f.Item.Attrs) || f.Mod != nil && f.Mod.Crate != nil && f.Mod.Crate.Name == "std" {
			f.track = 2
		} else if f.Impl != nil && f.Impl.Trait != nil {
			if tf, ok := f.Impl.Trait.Fns[f.Name]; ok && hasTrackCaller(tf.Item.Attrs) {
				f.track = 2
			}
		}
	}
	return f.track == 2
}

// traitDeclTracked reports whether the trait method declaration f
// implements is #[track_caller].
func (f *FnDef) traitDeclTracked() bool {
	if f.Impl == nil || f.Impl.Trait == nil {
		return false
	}
	tf, ok := f.Impl.Trait.Fns[f.Name]
	return ok && hasTrackCaller(tf.Item.Attrs)
}

// TrackCallerUser reports whether a user (non-std) fn is #[track_caller],
// by its own attribute or the attribute of the user trait method it
// implements.
func (f *FnDef) TrackCallerUser() bool {
	if f.Item == nil || f.Mod != nil && f.Mod.Crate != nil && f.Mod.Crate.Name == "std" {
		return false
	}
	return hasTrackCaller(f.Item.Attrs) || f.TraitDeclTrackedUser()
}

// TraitDeclTrackedUser reports whether the user trait method declaration f
// implements is #[track_caller].
func (f *FnDef) TraitDeclTrackedUser() bool {
	if f.Impl == nil || f.Impl.Trait == nil {
		return false
	}
	tf, ok := f.Impl.Trait.Fns[f.Name]
	if !ok || tf.Mod != nil && tf.Mod.Crate != nil && tf.Mod.Crate.Name == "std" {
		return false
	}
	return hasTrackCaller(tf.Item.Attrs)
}

// TrackCallerImplOnly reports whether f carries #[track_caller] on the impl
// method alone: through a vtable it reports its own declaration.
func (f *FnDef) TrackCallerImplOnly() bool {
	return f.Item != nil && f.Impl != nil && f.Impl.Trait != nil && hasTrackCaller(f.Item.Attrs) && !f.traitDeclTracked()
}

func hasTrackCaller(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		if a.Path == "track_caller" {
			return true
		}
	}
	return false
}

// ConstDef is a const or static item.
type ConstDef struct {
	Name       string
	Pos        syntax.Pos
	Type       syntax.Type
	Expr       syntax.Expr
	Mod        *Module
	Static     bool
	Mut        bool // `static mut`
	val        *Value
	evaluating bool
}

// TypeAlias is a `type X = Y;` item.
type TypeAlias struct {
	Name     string
	Item     *syntax.TypeAliasItem
	Mod      *Module
	Generics []string
}

// CallableKind classifies callables.
type CallableKind uint8

const (
	CUser CallableKind = iota
	CNative
	CClosure
	CCtor
)

// NativeFn implements a runtime-provided function.
type NativeFn func(in *Interp, args []Value, want *Ty) Value

// Callable is a function value.
type Callable struct {
	Kind    CallableKind
	Name    string
	Fn      *FnDef
	TyArgs  map[string]*Ty
	SelfTy  *Ty
	Native  NativeFn
	Closure *Closure
	Ctor    *TypeDef
	Variant int // -1 for tuple struct constructors
	// Reified marks a fn item coerced to a fn pointer: a #[track_caller]
	// target then reports its own declaration as the caller.
	Reified bool
	// FnTy records the explicit fn pointer type after a cast/coercion
	// (`good as fn(&String) -> Foo`), preserving higher-rank lifetimes for Any/TypeId.
	FnTy *Ty
}

// ---------------------------------------------------------------------------
// Modules

// Module is a module scope.
type Module struct {
	Name   string
	Path   string
	Parent *Module
	Crate  *Crate
	Dir    string // directory for out-of-line child modules
	File   string // source file the module's items are written in
	inline bool   // declared with a body (`mod m { .. }`)
	Types  map[string]any
	Values map[string]any
	Macros map[string]*MacroDef
	Globs  []*importRef
	// impls declared in this module (resolved in a later pass)
	pendingImpls []*Impl
	// pendingEnums have discriminants that wait until every item exists.
	pendingEnums []*TypeDef
	ConstBlocks  []*Module // anonymous `{const}` scopes from `const _: () = { ... };`
	isBlock      bool      // scope of items declared inside a block
	fromMacro    bool      // module declared by macro expansion
	// private holds, per name, a bit (1<<ns) for each namespace in which
	// the user crate declares or imports the name without `pub`.
	private map[string]uint8
}

func (m *Module) markPrivate(name string, bits uint8) {
	if m.private == nil {
		m.private = map[string]uint8{}
	}
	m.private[name] |= bits
}

// ImportPath returns the path of the `use` that brings value name into
// scope at m (block scopes included), or nil when name is declared
// locally or not imported by name.
func (m *Module) ImportPath(name string) []string {
	for cur := m; cur != nil; cur = cur.Parent {
		if v, ok := cur.Values[name]; ok {
			if ir, isImport := v.(*importRef); isImport {
				return ir.Path
			}
			return nil
		}
		if !cur.isBlock {
			return nil
		}
	}
	return nil
}

// TypeImportPath is ImportPath for the type namespace (`use
// core::slice::Iter as SliceIter;` gives ["core", "slice", "Iter"]).
func (m *Module) TypeImportPath(name string) []string {
	for cur := m; cur != nil; cur = cur.Parent {
		if v, ok := cur.Types[name]; ok {
			if ir, isImport := v.(*importRef); isImport {
				return ir.Path
			}
			return nil
		}
		if !cur.isBlock {
			return nil
		}
	}
	return nil
}

// isPrivate reports whether name, as seen in namespace ns of m, is private
// (ns < 0: in every namespace where m defines it).
func (m *Module) isPrivate(name string, ns int) bool {
	bits := m.private[name]
	if bits == 0 {
		return false
	}
	if ns >= 0 {
		return bits&(1<<ns) != 0
	}
	if _, ok := m.Types[name]; ok && bits&(1<<nsType) == 0 {
		return false
	}
	if _, ok := m.Values[name]; ok && bits&(1<<nsValue) == 0 {
		return false
	}
	if md, ok := m.Macros[name]; ok && md != nil {
		if md.procMacro != nil || md.builtin != "" {
			return false
		}
		if md.item != nil {
			for _, a := range md.item.Attrs {
				if a.Path == "macro_export" {
					return false
				}
			}
		}
	}
	return true
}

// Crate is a compilation unit (the user program or the runtime prelude).
type Crate struct {
	Name    string
	Root    *Module
	Edition syntax.Edition
	Envs    map[string]string
	Externs map[string]*Module // root-level `extern crate foo as bar;` aliases visible across submodules
	Cfg     syntax.CfgFlags
}

// importRef is an unresolved `use` path.
type importRef struct {
	Path     []string
	From     *Module
	resolved any
	busy     bool
	ns       int
	pub      bool // glob imports: `pub use path::*` (re-exports what it imports)
}

const (
	nsType = iota
	nsValue
	nsMacro
)

func newModule(name string, parent *Module, crate *Crate) *Module {
	m := &Module{
		Name:   name,
		Parent: parent,
		Crate:  crate,
		Types:  map[string]any{},
		Values: map[string]any{},
		Macros: map[string]*MacroDef{},
	}
	if parent != nil {
		m.Path = parent.Path + "::" + name
		m.Dir = parent.Dir
		m.File = parent.File
	} else {
		m.Path = name
	}
	return m
}

// ---------------------------------------------------------------------------
// Runtime types

// TyK classifies runtime types.
type TyK uint8

const (
	TyDef   TyK = iota // nominal type (includes primitives)
	TyParam            // unbound generic parameter
	TyInfer            // unknown
	TyDyn              // dyn Trait / impl Trait
	TyNever
)

// Ty is a runtime type used for type-directed dispatch (collect, parse,
// Default, From/Into, literal typing, impl selection).
type Ty struct {
	K      TyK
	Def    *TypeDef
	Args   []*Ty
	Len    int
	Mut    bool
	Name   string // parameter name
	Traits []*TraitDef
	// Associated type bindings for dyn/impl traits (Iterator<Item = T>).
	Assoc map[string]*Ty
	// Const is the value of a const generic argument (`Foo<3>`, `f::<N>()`).
	Const *Value
	// TraitArgs are the type arguments of a dyn type's first trait
	// (`dyn Bar<bool>`: [bool]).
	TraitArgs []*Ty
	// Lifetimes holds lifetime arguments on references, nominal types, or dyn traits.
	Lifetimes []string
	// ForLifetimes holds higher-rank lifetime binder parameters (`for<'a, 'b>`).
	ForLifetimes []string
	// Closure uniquely identifies a closure's anonymous type for TypeId.
	Closure *syntax.ClosureExpr
	// IsImpl distinguishes `impl Trait` from `dyn Trait` on TyDyn.
	IsImpl bool
	// IsAPIT marks an argument-position `impl Trait` (does not leak auto traits).
	IsAPIT bool
	// MaybeUnsized records `+ ?Sized` on `impl Trait`.
	MaybeUnsized bool
}

var inferTy = &Ty{K: TyInfer}

func defTy(d *TypeDef, args ...*Ty) *Ty { return &Ty{K: TyDef, Def: d, Args: args} }

func (t *Ty) arg(i int) *Ty {
	if t == nil || i >= len(t.Args) {
		return nil
	}
	return t.Args[i]
}

func (t *Ty) known() bool { return t != nil && t.K == TyDef }

func (t *Ty) String() string {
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
			names = append(names, tr.Name)
		}
		return "dyn " + strings.Join(names, " + ")
	}
	d := t.Def
	switch d {
	case refDef:
		if t.Mut {
			return "&mut " + t.arg(0).String()
		}
		return "&" + t.arg(0).String()
	case sliceDef:
		return "[" + t.arg(0).String() + "]"
	case arrayDef:
		return "[" + t.arg(0).String() + "; " + itoa(t.Len) + "]"
	case tupleDef:
		var parts []string
		for _, a := range t.Args {
			parts = append(parts, a.String())
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	if len(t.Args) == 0 {
		return d.Path
	}
	var parts []string
	for _, a := range t.Args {
		parts = append(parts, a.String())
	}
	return d.Path + "<" + strings.Join(parts, ", ") + ">"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
