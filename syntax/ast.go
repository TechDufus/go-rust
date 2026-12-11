package syntax

// ---------------------------------------------------------------------------
// Common

// Attr is an outer or inner attribute: #[path tokens] / #![path tokens].
type Attr struct {
	Pos    Pos
	Inner  bool
	Path   string // e.g. "derive", "cfg", "doc", "allow"
	Tokens []Token
	// NamePos is the position of the path of an attribute produced by
	// cfg_attr (zero otherwise: it follows `#[` there).
	NamePos Pos
	// UnsafePos is the position of `unsafe` in `#[unsafe(no_mangle)]` (zero
	// when the attribute is not written unsafe).
	UnsafePos Pos
}

// Visibility of an item.
type Vis struct {
	Pub   bool
	Scope string // "", "crate", "super", "self", or "in path"
	Pos   Pos    // position of scope keyword or path in `pub(...)`
	Path  *Path  // path in `pub(in path)`
}

// GenericArg is a lifetime, type, const expression, or associated item
// constraint/binding inside angle brackets.
type GenericArg struct {
	Lifetime string
	LtPos    Pos // position of Lifetime
	Type     Type
	Const    Expr
	// Associated type binding (Name = Type) or constraint (Name: Bounds).
	AssocName  string
	AssocPos   Pos // position of AssocName
	AssocArgs  *GenericArgs
	AssocBound []Bound
}

// GenericArgs is either <...> args or Fn-sugar (A, B) -> C.
type GenericArgs struct {
	Args []GenericArg
	// Parenthesized sugar: Fn(A, B) -> C
	Paren  bool
	Inputs []Type
	Output Type
}

// PathSegment is one segment of a path.
type PathSegment struct {
	Pos  Pos
	Name string
	Args *GenericArgs
	Mark uint32 // hygiene mark (single-segment local lookups)
}

// Path is a (possibly qualified) path like ::a::b<T>::c or <T as Tr>::x.
type Path struct {
	Pos      Pos
	Global   bool
	QSelf    Type // <QSelf as Trait>::rest
	QTrait   *Path
	Segments []PathSegment
}

// Generics declares generic parameters and where clauses.
type Generics struct {
	Params []GenericParam
	Where  []WherePredicate
}

// GenericParamKind kinds.
type GenericParamKind uint8

const (
	LifetimeParam GenericParamKind = iota
	TypeParam
	ConstParam
)

type GenericParam struct {
	Pos          Pos
	Attrs        []Attr
	Kind         GenericParamKind
	Name         string
	Bounds       []Bound // for lifetimes, bounds use Lifetime field
	Default      Type    // type param default
	Type         Type    // const param type
	ConstDefault Expr
}

type WherePredicate struct {
	ForLifetimes []string
	ForTyPos     Pos    // the first non-lifetime parameter of the for<..> binder
	Lifetime     string // 'a: 'b + 'c
	LtPos        Pos    // position of Lifetime
	Type         Type
	Bounds       []Bound
}

// Bound is a trait bound or lifetime bound.
type Bound struct {
	Lifetime     string
	LtPos        Pos      // position of Lifetime
	UseArgs      []string // arguments of `use<'a, T>` when Lifetime == "use"
	Maybe        bool     // ?Sized
	Const        bool     // ~const / const
	Async        bool     // async Fn() (unstable)
	AsyncPos     Pos      // the `async` keyword
	ForLifetimes []string
	ForTyPos     Pos // the first non-lifetime parameter of the for<..> binder
	Trait        *Path
}

// ---------------------------------------------------------------------------
// Items

type Item interface {
	itemNode()
	ItemPos() Pos
}

type ItemBase struct {
	Pos   Pos
	Attrs []Attr
	Vis   Vis
}

func (b *ItemBase) ItemPos() Pos { return b.Pos }

func (b *ItemBase) PrependAttrs(a []Attr) {
	if len(a) == 0 {
		return
	}
	merged := make([]Attr, 0, len(a)+len(b.Attrs))
	merged = append(merged, a...)
	merged = append(merged, b.Attrs...)
	b.Attrs = merged
}

type FnSig struct {
	Const     bool
	Async     bool
	Unsafe    bool
	Safe      bool // `safe fn` in an `unsafe extern` block
	Extern    bool
	ABI       string
	ABIPos    Pos // the ABI string literal, when written
	Generics  Generics
	GenPos    Pos // the `<` of the generics, or the `(` when there are none
	NamePos   Pos // the function's name (zero for fn pointer types and closures)
	SelfParam *SelfParam
	Params    []Param
	Variadic  bool
	// VarArgs is the binding of a C-variadic definition (`mut ap: ...`).
	VarArgs Pat
	Ret     Type // nil means ()
}

type SelfParam struct {
	Pos      Pos // first token (`self`, `mut` or `&`)
	Ref      bool
	Lifetime string
	LtPos    Pos  // position of Lifetime
	Mut      bool // &mut self, or mut self
	Type     Type // self: Type
}

type Param struct {
	Attrs []Attr
	Pat   Pat
	Type  Type
}

type FnItem struct {
	ItemBase
	Name    string
	Sig     FnSig
	Body    *BlockExpr // nil for trait method declarations / extern fns
	Default bool       // `default fn` (specialization)
}

type StructKind uint8

const (
	NamedFields StructKind = iota
	TupleFields
	UnitStruct
)

type Field struct {
	Attrs   []Attr
	Vis     Vis
	Start   Pos    // the field's first token after its attributes (visibility, name or type)
	Pos     Pos    // the field's name (zero for tuple fields)
	Name    string // empty for tuple fields
	Type    Type
	Default Expr
}

type StructItem struct {
	ItemBase
	NamePos  Pos
	Name     string
	Generics Generics
	Kind     StructKind
	Fields   []Field
	Union    bool
}

type Variant struct {
	Attrs        []Attr
	Pos          Pos // the variant's name
	Name         string
	Kind         StructKind
	Fields       []Field
	Discriminant Expr
}

type EnumItem struct {
	ItemBase
	NamePos  Pos
	Name     string
	Generics Generics
	Variants []Variant
}

type ImplItem struct {
	ItemBase
	Unsafe   bool
	Default  bool
	Const    bool
	Generics Generics
	Negative bool
	NegPos   Pos // the `!` of a negative impl
	Trait    *Path
	SelfTy   Type
	Items    []Item
}

type TraitItem struct {
	ItemBase
	Unsafe      bool
	Auto        bool
	Name        string
	Generics    Generics
	Supertraits []Bound
	Items       []Item
	Alias       bool // trait A = B;
}

// TypeAliasItem covers both `type X = T;` and associated types in traits/impls.
type TypeAliasItem struct {
	ItemBase
	Name     string
	Generics Generics
	Bounds   []Bound
	Type     Type // may be nil in traits
	Default  bool // `default type` (specialization)
}

type ConstItem struct {
	ItemBase
	Name     string // "_" allowed
	Generics Generics
	Type     Type
	Value    Expr // may be nil in traits
	Default  bool // `default const` (specialization)
}

type StaticItem struct {
	ItemBase
	Mut   bool
	Name  string
	Type  Type
	Value Expr
}

type ModItem struct {
	ItemBase
	Name       string
	Unsafe     bool
	Inline     bool // has a body
	Items      []Item
	InnerAttrs []Attr
}

type UseTree struct {
	Pos      Pos      // first token of this (sub)tree
	Path     []string // prefix segments (may start with "" for global ::)
	SegPos   []Pos    // the position of each segment of Path
	Glob     bool
	Children []*UseTree // { ... }
	Nested   bool
	Rename   string // as name ("_" allowed)
}

type UseItem struct {
	ItemBase
	Tree *UseTree
}

type ExternCrateItem struct {
	ItemBase
	Name   string
	Rename string
}

type ExternBlockItem struct {
	ItemBase
	Unsafe bool
	ABI    string
	ABIPos Pos // the ABI string literal, when written
	Items  []Item
}

// MacroRulesItem is `macro_rules! name { rules }`.
type MacroRulesItem struct {
	ItemBase
	Name  string
	Rules []MacroRule
}

// Macro2Item is `macro name(...) { ... }` (decl_macro).
type Macro2Item struct {
	ItemBase
	Name  string
	Rules []MacroRule
}

// DelegationItem is `reuse path ...;` (fn_delegation, unstable); its body is
// not kept.
type DelegationItem struct {
	ItemBase
}

type MacroRule struct {
	Matcher []Token // contents of the matcher delimiter (without the delimiters)
	Body    []Token // contents of the transcriber delimiter
}

// MacroCall is a macro invocation path!(tokens).
type MacroCall struct {
	Pos    Pos
	Path   *Path
	Delim  byte // '(', '[', or '{'
	Tokens []Token
	// Site is the outermost user-code invocation this call was expanded
	// from (zero when written directly); line!/column! report it.
	Site Pos
}

// MacroItem is a macro invocation in item position.
type MacroItem struct {
	ItemBase
	Mac *MacroCall
}

func (*FnItem) itemNode()          {}
func (*StructItem) itemNode()      {}
func (*EnumItem) itemNode()        {}
func (*ImplItem) itemNode()        {}
func (*TraitItem) itemNode()       {}
func (*TypeAliasItem) itemNode()   {}
func (*ConstItem) itemNode()       {}
func (*StaticItem) itemNode()      {}
func (*ModItem) itemNode()         {}
func (*UseItem) itemNode()         {}
func (*ExternCrateItem) itemNode() {}
func (*ExternBlockItem) itemNode() {}
func (*MacroRulesItem) itemNode()  {}
func (*Macro2Item) itemNode()      {}
func (*DelegationItem) itemNode()  {}
func (*MacroItem) itemNode()       {}

// File is a parsed source file.
type File struct {
	Name  string
	Attrs []Attr // inner attributes
	Items []Item
	// ExprAttrs maps expressions to the position of the outer attribute
	// written before them where rustc does not allow one on stable
	// (`let x = #[a] e;`): not a statement, list element, arm or field.
	ExprAttrs map[Expr]Pos
	// ExprAttrList records outer attributes attached to expressions (outside
	// `#[cfg(false)]` regions) so attribute-shape checks can validate them.
	ExprAttrList []Attr
	// Gates are unstable syntax rustc rejects before cfg-stripping.
	Gates []Gate
}

// Gate is a use of unstable syntax at Pos (rustc's E0658 message Msg).
type Gate struct {
	Pos Pos
	Msg string
}

// ---------------------------------------------------------------------------
// Types

type Type interface{ typeNode() }

type PathType struct{ Path *Path }
type RefType struct {
	Pos      Pos // the `&`
	Lifetime string
	LtPos    Pos // position of Lifetime
	Mut      bool
	Elem     Type
}
type PtrType struct {
	Pos  Pos // the `*`
	Mut  bool
	Elem Type
}
type SliceType struct {
	Pos  Pos // the `[`
	Elem Type
}
type ArrayType struct {
	Pos  Pos // the `[`
	Elem Type
	Len  Expr
}
type TupleType struct {
	Pos   Pos // the `(`
	Elems []Type
}
type NeverType struct{ Pos Pos }
type InferType struct{ Pos Pos } // Pos is zero for a 2015 anonymous parameter's implied type
type ImplTraitType struct {
	Pos    Pos // the `impl` keyword
	Bounds []Bound
}
type DynTraitType struct {
	Pos    Pos // the `dyn` keyword (or the first bound of a bare trait object)
	Bounds []Bound
	Bare   bool // written without `dyn` (2015-style trait object)
}
type FnPtrType struct {
	Pos          Pos // the first token (`for`, `unsafe`, `extern` or `fn`)
	ForLifetimes []string
	ForTyPos     Pos // the first non-lifetime parameter of the for<..> binder
	Unsafe       bool
	ABI          string
	ABIPos       Pos // the ABI string literal, when written
	Params       []Type
	Variadic     bool
	Ret          Type
}
type MacroType struct{ Mac *MacroCall }
type ParenType struct {
	Pos  Pos // the `(`
	Elem Type
}

func (*PathType) typeNode()      {}
func (*RefType) typeNode()       {}
func (*PtrType) typeNode()       {}
func (*SliceType) typeNode()     {}
func (*ArrayType) typeNode()     {}
func (*TupleType) typeNode()     {}
func (*NeverType) typeNode()     {}
func (*InferType) typeNode()     {}
func (*ImplTraitType) typeNode() {}
func (*DynTraitType) typeNode()  {}
func (*FnPtrType) typeNode()     {}
func (*MacroType) typeNode()     {}
func (*ParenType) typeNode()     {}

// ---------------------------------------------------------------------------
// Patterns

type Pat interface{ patNode() }

type WildPat struct{ Pos Pos }
type RestPat struct{ Pos Pos }
type IdentPat struct {
	ByRef bool
	Mut   bool // `mut x` or `ref mut x`
	Name  string
	Sub   Pat // x @ pat
	Pos   Pos
	Mark  uint32
}
type LitPat struct{ Lit Expr } // literal, possibly negated
type RangePat struct {
	Lo, Hi    Expr // nil for open ends; Exprs are LitExpr, PathExpr, or negated literal
	Inclusive bool
}
type RefPat struct {
	Pos  Pos // the `&`
	Mut  bool
	Elem Pat
}
type TuplePat struct {
	Elems []Pat
	Pos   Pos
}
type SlicePat struct {
	Elems []Pat
	Pos   Pos // the `[`
}
type PathPat struct{ Path *Path }
type TupleStructPat struct {
	Path  *Path
	Elems []Pat
}
type FieldPat struct {
	Attrs     []Attr
	Name      string
	Pat       Pat
	Shorthand bool
}
type StructPat struct {
	Path   *Path
	Fields []FieldPat
	Rest   bool
}
type OrPat struct{ Alts []Pat }
type MacroPat struct{ Mac *MacroCall }
type BoxPat struct {
	Elem Pat
	Pos  Pos // the `box` keyword
}
type ParenPat struct{ Elem Pat }

func (*WildPat) patNode()        {}
func (*RestPat) patNode()        {}
func (*IdentPat) patNode()       {}
func (*LitPat) patNode()         {}
func (*RangePat) patNode()       {}
func (*RefPat) patNode()         {}
func (*TuplePat) patNode()       {}
func (*SlicePat) patNode()       {}
func (*PathPat) patNode()        {}
func (*TupleStructPat) patNode() {}
func (*StructPat) patNode()      {}
func (*OrPat) patNode()          {}
func (*MacroPat) patNode()       {}
func (*BoxPat) patNode()         {}
func (*ParenPat) patNode()       {}

// ---------------------------------------------------------------------------
// Statements

type Stmt interface{ stmtNode() }

type LetStmt struct {
	Pos   Pos
	Attrs []Attr
	Pat   Pat
	Type  Type
	Init  Expr
	Else  *BlockExpr
	// Inferred is a type the static checker inferred for an unannotated
	// binding from later uses (an *interp.Ty), used by the interpreter as
	// if written: `let mut x = Vec::new(); ...; x.push(0u32);`.
	Inferred any
}
type ExprStmt struct {
	Expr Expr
	Semi bool
	// Implicit marks a block-like statement (`if c {}`, `match`, ...) not
	// in tail position that has no written `;` (Semi is set for it).
	Implicit bool
	Attrs    []Attr // outer attributes of the statement (lint levels)
}
type ItemStmt struct{ Item Item }
type EmptyStmt struct{}

// MacroStmt is a macro invocation in statement position.
type MacroStmt struct {
	Attrs []Attr
	Mac   *MacroCall
	Semi  bool
}

func (*LetStmt) stmtNode()   {}
func (*ExprStmt) stmtNode()  {}
func (*ItemStmt) stmtNode()  {}
func (*EmptyStmt) stmtNode() {}
func (*MacroStmt) stmtNode() {}

// ---------------------------------------------------------------------------
// Expressions

type Expr interface {
	exprNode()
	ExprPos() Pos
}

type ExprBase struct{ Pos Pos }

func (b *ExprBase) ExprPos() Pos { return b.Pos }

type LitKind uint8

const (
	LitInt LitKind = iota
	LitFloat
	LitBool
	LitChar
	LitByte
	LitStr
	LitByteStr
	LitCStr
)

type LitExpr struct {
	ExprBase
	Kind   LitKind
	Text   string // source spelling (ints, floats)
	Val    string // decoded content (strings, chars)
	Bool   bool
	Suffix string
	// Precomputed numeric values (set by the parser).
	U   uint64 // integer literal value when it fits in 64 bits
	UOK bool
	F   float64 // float literal value (as f64)
	FOK bool
}

type PathExpr struct {
	ExprBase
	Path *Path
}

type UnaryExpr struct {
	ExprBase
	Op string // "-", "!", "*"
	X  Expr
}

type RefExpr struct {
	ExprBase
	Mut bool
	Raw bool // &raw const / &raw mut
	X   Expr
}

type BinaryExpr struct {
	ExprBase
	Op   string
	L, R Expr
}

type AssignExpr struct {
	ExprBase
	Op   string // "=", "+=", ...
	L, R Expr
	// RPure caches whether R is side-effect free (0 unknown, 1 no, 2 yes);
	// set by the interpreter.
	RPure uint8
	// LhsFirst is set by the static checker for a compound assignment whose
	// left operand has a known non-primitive type: it is an operator
	// trait call, so the place is evaluated before the right operand.
	LhsFirst bool
}

type CastExpr struct {
	ExprBase
	X    Expr
	Type Type
}

type TypeAscribeExpr struct {
	ExprBase
	X    Expr
	Type Type
}

type CallExpr struct {
	ExprBase
	Fn   Expr
	Args []Expr
}

type MethodCallExpr struct {
	ExprBase
	Recv   Expr
	Method string
	Turbo  *GenericArgs
	Args   []Expr
	// DynRecv is set by the static checker when the receiver is known to
	// be a trait object (after autoderef), e.g. `&dyn Tr` or `Box<dyn Tr>`.
	DynRecv bool
	// DynArgs is set by the static checker alongside DynRecv: the
	// interpreter's resolved type arguments of the object's trait.
	DynArgs any
}

type FieldExpr struct {
	ExprBase
	X    Expr
	Name string // identifier or tuple index ("0", "1")
}

type IndexExpr struct {
	ExprBase
	X, Index Expr
}

type TryExpr struct {
	ExprBase
	X Expr
}

type AwaitExpr struct {
	ExprBase
	X Expr
}

type RangeExpr struct {
	ExprBase
	Lo, Hi    Expr
	Inclusive bool
}

type TupleExpr struct {
	ExprBase
	Elems []Expr
}

type ParenExpr struct {
	ExprBase
	X Expr
}

type ArrayExpr struct {
	ExprBase
	Elems []Expr
}

type ArrayRepeatExpr struct {
	ExprBase
	Elem, Len Expr
}

type FieldInit struct {
	Pos       Pos // the field name
	Name      string
	Value     Expr
	Shorthand bool
}

type StructExpr struct {
	ExprBase
	Path   *Path
	Fields []FieldInit
	Base   Expr // ..base
	Rest   bool // `..` without base (default field values)
}

type BlockExpr struct {
	ExprBase
	Label  string
	Unsafe bool
	// UnsafePos is the position of the `unsafe` keyword of an unsafe block.
	UnsafePos Pos
	Async     bool
	Const     bool
	Move      bool
	Try       bool
	Stmts     []Stmt
	Attrs     []Attr // inner attributes
}

type IfExpr struct {
	ExprBase
	Cond Expr // may contain LetExpr chains joined by &&
	Then *BlockExpr
	Else Expr // *BlockExpr or *IfExpr
}

// LetExpr is `let PAT = EXPR` inside if/while conditions.
type LetExpr struct {
	ExprBase
	Pat Pat
	X   Expr
}

type WhileExpr struct {
	ExprBase
	Label string
	Cond  Expr
	Body  *BlockExpr
}

type LoopExpr struct {
	ExprBase
	Label string
	Body  *BlockExpr
}

type ForExpr struct {
	ExprBase
	Label string
	Pat   Pat
	Iter  Expr
	Body  *BlockExpr
}

type MatchArm struct {
	Attrs []Attr
	Pat   Pat
	Guard Expr
	Body  Expr
}

type MatchExpr struct {
	ExprBase
	X    Expr
	Arms []MatchArm
}

type ClosureParam struct {
	Pat  Pat
	Type Type
}

type ClosureExpr struct {
	ExprBase
	Move        bool
	Async       bool
	Binder      bool     // for<'a> |x| ... (unstable)
	BinderPos   Pos      // the `for` keyword
	BinderNames []string // the binder's parameters
	ForTyPos    Pos      // the first non-lifetime parameter of the binder
	Params      []ClosureParam
	Ret         Type
	Body        Expr
}

type ReturnExpr struct {
	ExprBase
	X Expr
}

type BreakExpr struct {
	ExprBase
	Label string
	X     Expr
}

type ContinueExpr struct {
	ExprBase
	Label string
}

type MacroExpr struct {
	ExprBase
	Mac *MacroCall
}

type UnderscoreExpr struct{ ExprBase }

// YeetExpr is `do yeet [expr]` (unstable).
type YeetExpr struct {
	ExprBase
	X Expr // may be nil
}

type YieldExpr struct {
	ExprBase
	X Expr
}

type BoxExpr struct {
	ExprBase
	X Expr
}

// BuiltinExpr is produced by expanding a compiler-builtin macro (vec!,
// println!, assert_eq!, ...). Name selects the runtime behaviour.
type BuiltinExpr struct {
	ExprBase
	Name string
	Args []Expr
	Fmt  *FormatArgsExpr
	Text string
}

// FormatArgsExpr is produced by builtin macro expansion of format strings.
type FormatArgsExpr struct {
	ExprBase
	Pieces []FmtPiece
	Args   []Expr
}

// FmtPiece is either literal text or a formatting placeholder.
type FmtPiece struct {
	Lit   string
	IsArg bool
	Arg   int // index into Args
	Spec  FmtSpec
}

// FmtSpec is a parsed format specification.
type FmtSpec struct {
	Fill      rune
	Align     byte // 0, '<', '^', '>'
	Sign      byte // 0, '+', '-'
	Alternate bool
	Zero      bool
	Width     int
	WidthArg  int    // -1 when absent; index into Args
	Prec      int    // -1 when absent
	PrecArg   int    // -1 when absent
	Trait     string // "", "?", "x", "X", "o", "b", "e", "E", "p", "x?", "X?"
	// Runtime takes fill, alignment, sign, #, 0, width and precision from the
	// Formatter being written to instead (`x.fmt(f)` delegation, native only).
	Runtime bool
}

func (*LitExpr) exprNode()         {}
func (*PathExpr) exprNode()        {}
func (*UnaryExpr) exprNode()       {}
func (*RefExpr) exprNode()         {}
func (*BinaryExpr) exprNode()      {}
func (*AssignExpr) exprNode()      {}
func (*CastExpr) exprNode()        {}
func (*TypeAscribeExpr) exprNode() {}
func (*CallExpr) exprNode()        {}
func (*MethodCallExpr) exprNode()  {}
func (*FieldExpr) exprNode()       {}
func (*IndexExpr) exprNode()       {}
func (*TryExpr) exprNode()         {}
func (*AwaitExpr) exprNode()       {}
func (*RangeExpr) exprNode()       {}
func (*TupleExpr) exprNode()       {}
func (*ParenExpr) exprNode()       {}
func (*ArrayExpr) exprNode()       {}
func (*ArrayRepeatExpr) exprNode() {}
func (*StructExpr) exprNode()      {}
func (*BlockExpr) exprNode()       {}
func (*IfExpr) exprNode()          {}
func (*LetExpr) exprNode()         {}
func (*WhileExpr) exprNode()       {}
func (*LoopExpr) exprNode()        {}
func (*ForExpr) exprNode()         {}
func (*MatchExpr) exprNode()       {}
func (*ClosureExpr) exprNode()     {}
func (*ReturnExpr) exprNode()      {}
func (*BreakExpr) exprNode()       {}
func (*ContinueExpr) exprNode()    {}
func (*MacroExpr) exprNode()       {}
func (*UnderscoreExpr) exprNode()  {}
func (*YieldExpr) exprNode()       {}
func (*YeetExpr) exprNode()        {}
func (*BoxExpr) exprNode()         {}
func (*FormatArgsExpr) exprNode()  {}
func (*BuiltinExpr) exprNode()     {}
