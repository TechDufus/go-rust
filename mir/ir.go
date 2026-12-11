// Package mir defines a monomorphized, explicitly typed, basic-block Mid-level
// Intermediate Representation (MIR) shared by all native codegen backends
// (codegen/c and future direct machine-code backends).
package mir

import "github.com/TechDufus/go-rust/syntax"

// Program is a fully monomorphized compilation unit ready for codegen.
type Program struct {
	Structs   []*StructDef
	Enums     []*EnumDef
	DynTraits []*DynTraitDef
	VTables   []*VTableDef
	Spawns    []*SpawnDef
	Statics   []*StaticDef
	Externs   []*ExternFn
	Functions []*Function
	Entry     string // mangled name of `main` (empty for library crates)
	InitFn    string // optional generated static initializer function
}

// SpawnDef describes a generated pthread trampoline for `std::thread::spawn`.
type SpawnDef struct {
	Name      string // C trampoline function name: gr_spawn_tramp_N
	EnvType   *Type  // closure env struct (nil for captureless fn)
	CallFn    string // MIR closure/fn name
	RetType   *Type  // T in JoinHandle<T>
	DropEnvFn string // optional drop glue for captured move env
}

// TypeKind classifies concrete monomorphized MIR types.
type TypeKind uint8

const (
	TyUnit TypeKind = iota
	TyNever
	TyBool
	TyChar
	TyI8
	TyI16
	TyI32
	TyI64
	TyI128
	TyIsize
	TyU8
	TyU16
	TyU32
	TyU64
	TyU128
	TyUsize
	TyF32
	TyF64
	TyRef          // &T / &mut T
	TyPtr          // *const T / *mut T
	TyStr          // &str (fat pointer: ptr + len)
	TySlice        // &[T] / &mut [T] (fat pointer: ptr + len)
	TyArray        // [T; N]
	TyTuple        // (T0, T1, ...)
	TyStruct       // monomorphized user struct or closure env
	TyEnum         // monomorphized user enum (tagged union)
	TyString       // std::string::String
	TyVec          // std::vec::Vec<T>
	TyBox          // std::boxed::Box<T>
	TyOption       // std::option::Option<T>
	TyResult       // std::result::Result<T, E>
	TyHashMap      // std::collections::HashMap<K, V>
	TyHashSet      // std::collections::HashSet<T>
	TyRc           // std::rc::Rc<T> / std::sync::Arc<T>
	TyRefCell      // std::cell::RefCell<T>
	TyCell         // std::cell::Cell<T>
	TyUnsafeCell   // std::cell::UnsafeCell<T>
	TyFile         // std::fs::File
	TyBufReader    // std::io::BufReader<T>
	TyInstant      // std::time::Instant
	TyRange        // Range<T> / RangeInclusive<T>
	TyFnPtr        // fn(Args...) -> Ret
	TyFormatter    // &mut std::fmt::Formatter
	TyDynTrait     // &dyn Trait / &mut dyn Trait / Box<dyn Trait> / Rc<dyn Trait> fat pointer
	TyMutex        // std::sync::Mutex<T>
	TyMutexGuard   // std::sync::MutexGuard<T>
	TyRwLock       // std::sync::RwLock<T>
	TyRwGuard      // std::sync::RwLockReadGuard<T> / RwLockWriteGuard<T>
	TyAtomic       // std::sync::atomic::Atomic*
	TyJoinHandle   // std::thread::JoinHandle<T>
	TySender       // std::sync::mpsc::Sender<T>
	TyReceiver     // std::sync::mpsc::Receiver<T>
	TyTcpListener  // std::net::TcpListener
	TyTcpStream    // std::net::TcpStream
	TyCommand      // std::process::Command
	TyOutput       // std::process::Output
	TyExitStatus   // std::process::ExitStatus
	TyDebugBuilder // fmt::DebugStruct/DebugTuple/DebugList/DebugSet/DebugMap; Name is the runtime kind (GR_DBG_*)
	TyHasher       // std::hash::DefaultHasher (SipHash-1-3)
	TyRandomState  // std::hash::RandomState (zero-sized here: fixed keys)
	TyStdout       // std::io::Stdout / StdoutLock (zero-sized handle)
	TyStderr       // std::io::Stderr / StderrLock (zero-sized handle)
	TyWeak         // std::rc::Weak<T> / std::sync::Weak<T>: a counted pointer to an Rc box (NULL when dangling)
)

// Type is a concrete, monomorphized MIR type.
type Type struct {
	Kind      TypeKind
	Name      string  // for TyStruct / TyEnum
	Elem      *Type   // for TyRef, TyPtr, TySlice, TyArray, TyVec, TyBox, TyOption, TyBufReader, TyRange
	Key       *Type   // for TyHashMap
	Val       *Type   // for TyHashMap
	Ok        *Type   // for TyResult
	Err       *Type   // for TyResult
	Elems     []*Type // for TyTuple, TyFnPtr params
	Ret       *Type   // for TyFnPtr return
	Len       int64   // for TyArray
	Mut       bool    // for TyRef, TyPtr, TySlice
	Inclusive bool    // for TyRange
	DynOwned  bool    // for TyDynTrait: true only for owned Box<dyn Trait>
	// DynRc marks a TyDynTrait that is an `Rc<dyn Trait>` / `Arc<dyn Trait>`:
	// data points at the value inside an Rc box (strong count before it);
	// clones count up, drops count down. Not part of identity.
	DynRc  bool
	NoDrop bool // for ManuallyDrop<T> / MaybeUninit<T>: suppress automatic drop glue
	FnOnce bool // for TyDynTrait `dyn FnOnce(..)`: a call consumes the value (not part of type identity)
	Deque  bool // for TyVec: std::collections::VecDeque<T> (Vec's layout, a distinct type)
	Heap   bool // for TyVec: std::collections::BinaryHeap<T> (Vec's layout, kept in max-heap order)
	// FatPtr marks a TySlice that is a raw pointer to an unsized slice
	// (`*const [T]`, `NonNull<[T]>`): same layout as `&[T]`, but its methods
	// are the pointer's (`as_ptr` keeps the fat pointer). Not part of identity.
	FatPtr bool
	// Uninit marks MaybeUninit<T> (erased to T with NoDrop; ManuallyDrop<T>
	// is NoDrop alone): its as_ptr points at the place itself. Not part of identity.
	Uninit bool
	// IterView marks a TyVec that models a std iterator (`vec::IntoIter<T>`,
	// a map's `IntoIter` / `Keys` / ...): Vec's layout, but Vec's inherent
	// methods (`dedup`, `push`) are not its methods, so trait methods such
	// as Itertools::dedup apply. Not part of identity.
	IterView bool
	// Guard marks a TyRef that is a RefCell borrow guard (`Ref<T>` /
	// `RefMut<T>`, Mut for the latter): the reference points into the cell
	// and dropping it releases the borrow. Not part of identity.
	Guard bool
	// ClosureID is the 1-based sequence number of the closure literal a
	// non-capturing closure's fn-pointer type came from (0 otherwise): its
	// TypeId is its own. Not part of identity.
	ClosureID int
	// LtSig is the lifetime structure of a fn-pointer / trait-object type
	// written with explicit lifetimes (TypeId distinguishes `fn(&'static T)`
	// from `for<'a> fn(&'a T)`); empty when all its lifetimes are elided.
	// Not part of identity.
	LtSig string
	// RawPtr marks a TyPtr written as a raw pointer (`*const T` / `*mut T`),
	// as opposed to NonNull<T> (also a TyPtr): `as_ref` yields an Option.
	// Not part of identity.
	RawPtr bool
}

// Common singleton primitive types.
var (
	UnitTy        = &Type{Kind: TyUnit}
	NeverTy       = &Type{Kind: TyNever}
	BoolTy        = &Type{Kind: TyBool}
	CharTy        = &Type{Kind: TyChar}
	I8Ty          = &Type{Kind: TyI8}
	I16Ty         = &Type{Kind: TyI16}
	I32Ty         = &Type{Kind: TyI32}
	I64Ty         = &Type{Kind: TyI64}
	I128Ty        = &Type{Kind: TyI128}
	IsizeTy       = &Type{Kind: TyIsize}
	U8Ty          = &Type{Kind: TyU8}
	U16Ty         = &Type{Kind: TyU16}
	U32Ty         = &Type{Kind: TyU32}
	U64Ty         = &Type{Kind: TyU64}
	U128Ty        = &Type{Kind: TyU128}
	UsizeTy       = &Type{Kind: TyUsize}
	F32Ty         = &Type{Kind: TyF32}
	F64Ty         = &Type{Kind: TyF64}
	StrTy         = &Type{Kind: TyStr}
	StringTy      = &Type{Kind: TyString}
	FileTy        = &Type{Kind: TyFile}
	InstantTy     = &Type{Kind: TyInstant}
	FormatterTy   = &Type{Kind: TyFormatter}
	TcpListenerTy = &Type{Kind: TyTcpListener}
	TcpStreamTy   = &Type{Kind: TyTcpStream}
	CommandTy     = &Type{Kind: TyCommand}
	OutputTy      = &Type{Kind: TyOutput}
	ExitStatusTy  = &Type{Kind: TyExitStatus}
	HasherTy      = &Type{Kind: TyHasher}
	RandomStateTy = &Type{Kind: TyRandomState}
	StdoutTy      = &Type{Kind: TyStdout}
	StderrTy      = &Type{Kind: TyStderr}
)

func (t *Type) IsInt() bool {
	if t == nil {
		return false
	}
	return t.Kind >= TyI8 && t.Kind <= TyUsize
}

func (t *Type) IsSignedInt() bool {
	if t == nil {
		return false
	}
	return t.Kind >= TyI8 && t.Kind <= TyIsize
}

func (t *Type) IsUnsignedInt() bool {
	if t == nil {
		return false
	}
	return t.Kind >= TyU8 && t.Kind <= TyUsize
}

func (t *Type) IsFloat() bool {
	if t == nil {
		return false
	}
	return t.Kind == TyF32 || t.Kind == TyF64
}

func (t *Type) IsNumeric() bool {
	return t.IsInt() || t.IsFloat()
}

// instantiationLimit is rustc's default recursion limit, applied to the
// nesting depth of a monomorphized function's type arguments.
const instantiationLimit = 128

// Depth is t's nesting depth (a scalar is 1), counted up to max.
func (t *Type) Depth(max int) int {
	if t == nil || max <= 0 {
		return 0
	}
	d := 0
	sub := func(c *Type) {
		if c != nil && d < max {
			if cd := c.Depth(max - 1); cd > d {
				d = cd
			}
		}
	}
	sub(t.Elem)
	sub(t.Key)
	sub(t.Val)
	sub(t.Ok)
	sub(t.Err)
	sub(t.Ret)
	for _, e := range t.Elems {
		sub(e)
	}
	return d + 1
}

func (t *Type) IsZeroSized() bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case TyUnit, TyNever:
		return true
	case TyTuple:
		return len(t.Elems) == 0
	case TyArray:
		return t.Len == 0 || t.Elem.IsZeroSized()
	}
	return false
}

// StructDef is a concrete monomorphized struct or union type.
type StructDef struct {
	// Pack is `#[repr(packed(N))]`'s N (1 for bare `packed`; 0: not packed).
	Pack    int
	Align   int    // N of #[repr(align(N))]; 0 when absent
	Name    string // mangled C-safe identifier
	Rust    string // display name (for Debug)
	ReprC   bool
	Tuple   bool
	IsUnion bool
	Fields  []Field
	// OnceFlag marks a closure environment whose body consumes captures
	// (FnOnce): its last field is a bool set when the body has run and moved
	// the captures out, after which dropping the environment drops nothing.
	OnceFlag bool
}

// Field is a struct or enum variant field.
type Field struct {
	Name string
	Type *Type
}

// EnumDef is a concrete monomorphized tagged union enum type.
type EnumDef struct {
	Name  string // mangled C-safe identifier
	Rust  string // display name (for Debug)
	ReprC bool
	// ReprInt is the integer type of `#[repr(u8)]`-style enums (nil otherwise):
	// the tag is stored in it, giving rustc's size and stride (byte arrays of
	// such an enum reinterpret as [u8; N] and back).
	ReprInt  *Type
	Variants []EnumVariant
}

// EnumVariant describes one variant of a monomorphized enum.
type EnumVariant struct {
	Name   string
	Disc   int64
	Tuple  bool
	Fields []Field
}

// DynTraitDef describes a trait-object fat pointer & vtable layout.
type DynTraitDef struct {
	Name      string  // mangled C struct name: e.g. gr_dyn_Foo
	Trait     string  // Rust trait name
	TraitArgs []*Type // concrete trait type arguments (e.g. [isize] for `dyn Foo<isize>`)
	Methods   []DynMethodSig
	// Upcasts lists the trait objects (DynTraitDef names) this one is
	// coerced to (`&dyn Sub` as `&dyn Super`): every vtable of this dyn
	// carries a pointer to the target's vtable for the same type.
	Upcasts []string
}

// DynMethodSig is one object-safe method slot in a trait-object vtable.
type DynMethodSig struct {
	Name   string
	Params []*Type // excluding self (void *)
	Ret    *Type
	// Consumes marks a `self: Box<Self>` receiver: the call takes the
	// trait object's box, so the caller must not drop it again.
	Consumes bool
}

// VTableDef is a concrete vtable instance pairing a DynTraitDef with an implementing type.
type VTableDef struct {
	Name     string   // mangled C vtable symbol: gr_vt_<Dyn>__for__<Impl>
	DynName  string   // DynTraitDef.Name
	ImplType *Type    // concrete implementing type
	DropFn   string   // optional drop function taking *ImplType
	Methods  []string // mangled concrete fn name per DynTraitDef.Methods slot
	ByVal    []bool   // whether concrete method takes `self` by value
	IsFnPtr  bool     // true if concrete type is a bare TyFnPtr (closure with no env)
	Upcasts  []string // vtable names per DynTraitDef.Upcasts entry
	// RustSize / RustAlign are rustc's size and alignment of ImplType when
	// modelled (HasRustLayout), else codegen uses the C sizeof / _Alignof;
	// TypeID is the value `TypeId::of::<ImplType>()` yields.
	RustSize      uint64
	RustAlign     uint64
	HasRustLayout bool
	TypeID        uint64
}

// StaticDef is a module-level static variable.
type StaticDef struct {
	Name         string
	Type         *Type
	Mut          bool
	HasConstInit bool
	InitVal      ConstVal
	// ThreadLocal marks a `thread_local!` static: one copy per thread,
	// initialised on first access by calling InitFn.
	ThreadLocal bool
	InitFn      string
}

// ExternFn is an `extern "C"` foreign function declaration.
type ExternFn struct {
	Name     string // link symbol name
	Params   []*Type
	Ret      *Type
	Variadic bool
}

// LocalID indexes into Function.Locals (0 is always the return place `_0`).
type LocalID int

// BlockID indexes into Function.Blocks (0 is always the entry block `bb0`).
type BlockID int

// Local is a stack slot / SSA-like variable inside a MIR function.
type Local struct {
	ID   LocalID
	Name string // user variable name (empty for compiler temps)
	Type *Type
	Mut  bool
}

// Function is one concrete monomorphized function in MIR.
type Function struct {
	Name    string // mangled symbol
	Rust    string // original Rust path/name
	Params  []LocalID
	RetType *Type
	Locals  []Local
	Blocks  []*BasicBlock
	ExportC bool
	// Memo marks a zero-argument function whose result is computed once
	// and then returned from a cache (a const item's value).
	Memo bool
	// Tracked marks a #[track_caller] function: it reads its caller's
	// location (set by each call site) on entry.
	Tracked bool
}

// BasicBlock is a straight-line sequence of statements ending in a Terminator.
type BasicBlock struct {
	ID    BlockID
	Stmts []Stmt
	Term  Terminator
}

// ProjKind classifies Place projections.
type ProjKind uint8

const (
	ProjDeref    ProjKind = iota // *place
	ProjField                    // place.field_idx
	ProjIndex                    // place[local]
	ProjDowncast                 // (place as VariantIdx)
)

// Projection steps into a Place.
type Projection struct {
	Kind       ProjKind
	FieldIdx   int
	FieldName  string
	IndexLocal LocalID
	VariantIdx int
	Type       *Type // resulting type after this projection
}

// Place identifies a memory location (lvalue).
type Place struct {
	Local LocalID
	Projs []Projection
	Type  *Type
}

// OpKind classifies an Operand.
type OpKind uint8

const (
	OpCopy OpKind = iota
	OpMove
	OpConst
)

// ConstKind classifies a compile-time constant value.
type ConstKind uint8

const (
	ConstUnit ConstKind = iota
	ConstBool
	ConstChar
	ConstInt
	ConstUint
	ConstFloat
	ConstStr
	ConstFnPtr
)

// ConstVal is a typed compile-time constant.
type ConstVal struct {
	Kind ConstKind
	Type *Type
	Bool bool
	Char rune
	Int  int64
	Uint uint64
	// Hi is the high 64 bits of a 128-bit integer that does not fit 64 bits
	// (Int/Uint then hold the low 64 bits); 0 otherwise.
	Hi    uint64
	Float float64
	Str   string
	Fn    string // mangled function name for ConstFnPtr
}

// Operand is a value passed to an rvalue or call.
type Operand struct {
	Kind  OpKind
	Place Place
	Const ConstVal
}

func (o Operand) Type() *Type {
	if o.Kind == OpConst {
		return o.Const.Type
	}
	return o.Place.Type
}

// RvalueKind classifies the RHS of an Assign statement.
type RvalueKind uint8

const (
	RvUse RvalueKind = iota
	RvUnary
	RvBinary
	RvCast
	RvRef
	RvAddrOf
	RvAggregate
	RvRepeat
	RvLen
	RvDiscriminant
	RvSlice
	RvIntrinsic
)

// AggKind classifies aggregate construction.
type AggKind uint8

const (
	AggTuple AggKind = iota
	AggArray
	AggStruct
	AggEnum
)

// Rvalue computes a value to store in a Place.
type Rvalue struct {
	Kind       RvalueKind
	Op         string // unary/binary operator ("+", "-", "==", "!", etc.)
	Left       Operand
	Right      Operand
	Place      Place   // for RvRef, RvAddrOf, RvLen, RvDiscriminant, RvSlice
	Mut        bool    // for RvRef, RvAddrOf, RvSlice
	CastTy     *Type   // for RvCast
	AggKind    AggKind // for RvAggregate
	AggName    string  // struct/enum name
	VariantIdx int     // enum variant index (or active field index for unions)
	Elems      []Operand
	RepeatLen  int64 // for RvRepeat
	// Slice bounds (optional; nil-like via HasLo/HasHi)
	HasLo, HasHi bool
	Inclusive    bool
	// Intrinsic call (runtime/std primitive)
	Intrinsic string
	TyArgs    []*Type
	FmtPieces []syntax.FmtPiece // for format/print intrinsics
	// Resulting type
	Type *Type
}

// StmtKind classifies a MIR statement inside a BasicBlock.
type StmtKind uint8

const (
	StmtAssign StmtKind = iota
	StmtEval            // evaluate an intrinsic with side effects (no dest)
	StmtDrop
	StmtNop
)

// Stmt is one non-branching statement in a BasicBlock.
type Stmt struct {
	Kind   StmtKind
	Place  Place
	Rvalue Rvalue
}

// TermKind classifies a BasicBlock terminator.
type TermKind uint8

const (
	TermGoto TermKind = iota
	TermSwitchInt
	TermCall
	TermReturn
	TermUnreachable
	TermPanic
)

// SwitchTarget maps an integer/bool value to a target block.
type SwitchTarget struct {
	Value  int64
	Target BlockID
}

// Terminator ends a BasicBlock and transfers control.
type Terminator struct {
	Kind      TermKind
	Target    BlockID
	Discr     Operand
	Targets   []SwitchTarget
	Otherwise BlockID
	// TermCall fields
	Callee    string   // mangled function name (or extern C name)
	IsExtern  bool     // calls an ExternFn directly
	Indirect  *Operand // non-nil for indirect call via fn pointer
	DynRecv   *Operand // non-nil for dynamic dispatch through TyDynTrait vtable
	DynMethod string   // method slot name in vtable
	Args      []Operand
	Dest      *Place
	Next      BlockID
	// TermPanic fields
	PanicMsg    Operand
	PanicStatic bool // the payload is a `&'static str` (a literal message), not a `String`
}
