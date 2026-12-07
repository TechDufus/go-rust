# Compile-time checks

Before running a program, `gorust run` (and `gorust check` on its own) rejects programs with
errors rustc reports, using rustc's error codes and positions. The checks are conservative: an error
is reported only when the checker can see it is certain, so no program rustc accepts is rejected
(see [Parity with rustc](../README.md#parity-with-rustc)). They currently reject 7,176 / 7,179
(99.96%) of `rustc`'s `tests/ui` compile-fail suite with matching error codes while maintaining
zero false rejections across all valid test corpora and crates.io library files.

Missing methods on std receivers count as certain only for names that Rust's std does not have
(`interp/std_method_names.go`, generated from the toolchain's rustdoc by
`scripts/gen-std-methods.sh`); a real std method gorust lacks fails only if it runs. They are
judged only when every `use` of the file resolves (or the crate itself defines a method of that
name): a trait from a file or crate that is not loaded may add any method.

Like rustc, `gorust check` recovers from syntax errors in items and block statements and lexes
past unknown characters (reading Unicode lookalikes of ASCII punctuation as ASCII): it reports
them and checks the rest of the file (a block-like statement with an error is skipped up to its
closing brace, so the statements after it are still checked; `;` between struct fields keeps
the struct, and an inclusive range pattern without an end is E0586, read as `X..`). Among the
syntax it rejects: fn qualifiers out of order
(`unsafe async fn`, `extern "C" unsafe fn`; a keyword other than `fn` after `extern "C"` ends
parsing, as in rustc), parameters without a type outside edition 2015 trait methods
(`fn f(x)`), chained ranges (`1..2..3`), `let` outside `if`/`while` conditions and match guards
(`!let x = 1`, `if (let ..)`), and let chains (`if let .. && ..`) before edition 2024; the last
two, like in rustc, without dropping the item. A `?` bound on a trait other than `Sized`
(`T: ?Send`) is rejected at the `?`, and a reserved keyword as a field name, field pattern or
`ref`/`mut` binding (`struct S { let: i32 }`, also `_` as a struct field's name; a failed
last statement leaves the block's value unknown). Foreign functions cannot have a body, `const`,
`async`, or a safety qualifier outside `unsafe extern`, and only associated functions take
`self`. Labels and lifetimes cannot be keywords (`'break`, `'static`, `'_` as labels at the label
and at each `break`/`continue`, edition-gated keyword lifetimes), and literals are checked as they
are lexed: each digit invalid for a binary or octal literal (`0o18`), digitless `0x`/`0o`/`0b`
(E0768), non-decimal float literals, integers past 128 bits, edition >= 2021 reserved prefixes
(`foo#`, `foo"`, `foo'`), invalid raw idents/lifetimes (`r#_`, `r#self`), >255 `#` on raw strings,
bare CR in doc comments, NUL bytes in C strings, invalid Unicode escapes, invalid literal suffixes
(including `_`), char literal errors (E0762), and confusable punctuation (`·`, `＆`). Additional
syntax/AST validation checks cover disallowed visibility qualifiers (E0449), invalid ABIs (E0703),
inclusive ranges without an end in expressions (E0586), bare trait-object `+` precedence (E0178),
`typeof(...)` (E0516), `async fn` in edition 2015 (E0670), never patterns (`!`) and
`macro_rules!` `attr()`/`derive()` feature gates (E0658), `extern { const }` / initialized
`extern` statics, `const async fn`, bodyless free/impl functions and constants, empty
`macro_rules! {}`, `pub macro_rules!`, non-first `self`, `for<'a: 'b>` bounds, disallowed/non-trailing
generic defaults (skipped under proc-macro attributes), generic args after constraints, `Item = 'a`,
`impl 'static`, `use<...>` in APITs, post-`=` `where` on free type aliases, `let mut _`/`let ref _`,
duplicate `..` in patterns, tuple-index shorthand in struct pats/exprs, `const { ... }` patterns,
`let ... else` trailing `}` / top-level `&&`/`||`, misplaced `_` expressions, and built-in
attribute meta-list syntax, with expanded per-member recovery inside `impl`/`trait`/`mod`/`struct`/`enum`
bodies, parameter/closure/pattern/bound/generic-arg lists, `pub(path)` (E0704), and parenthesized
type arguments (E0214) so downstream semantic diagnostics still fire. `gorust check` defaults to
`--crate-type bin` (requiring a `main` entry point unless `#![no_main]` or a library `#![crate_type]`
is declared, reporting E0601 at the end of the last token) and accepts `--crate-type lib` (or `rlib`,
`dylib`, `cdylib`, `staticlib`, `proc-macro`) to check library crates without entry-point requirements.

Every check has a test under `testdata/check_fail/` whose errors must match rustc's codes, lines
and columns exactly (recorded in `<name>.errors`), together with valid look-alikes that must stay
accepted.

## Names

Unresolved values (including a local named in a module-level `macro_rules!` body, which sees
only its own expansion's locals), types, traits, modules and imports (E0425, E0405, E0433,
E0432, E0422), including a missing middle segment of a path into a crate module (including closed
main-crate glob re-export chains, or using a value/function as a path prefix like
`mpsc::channel::new`) or into the root of std, core or alloc (`std::hahmap::HashMap`, checked against
the modules rustdoc lists), invalid `use` and path keyword placements (`::super`, `::crate`,
non-start `::`/`super`/`crate`/`$crate`, non-final `self`, overflowing `super` in `use`, patterns,
or expressions, and 3+-segment imports with an unresolved head), `pub(super)` and `pub(in ...)`
visibility paths (unresolved modules E0433, non-module targets E0577, non-ancestor modules E0742,
edition 2018+ relative paths, and unexpected generic arguments), imports through a struct, type alias,
function or variant (`use S::new;`, `use E::V::{self};`, `use Alias::*;`, also empty `use S::{};`),
a module glob-imported into itself (`use self::*;`), `Self::X` outside an impl, trait or type
definition, a variant followed by more segments, attribute paths whose head is not a tool
(`#[stable::skip]`) or disallowed `std::`/`core::` built-in attribute/derive paths (`#[core::bench]`,
`#[derive(Tr::Anything)]`), derive macros not in scope (`#[derive(Sync)]`, `#[derive(Eqr)]`; names a
`use` imports count, and a file with another `extern crate` or a glob import is not judged),
`macro_rules!` macros used before their definition (textual scope; not for `#[macro_export]`
ones), types used as values (E0423), private items (E0603, including `std::sys` private std modules, empty brace imports
`use m::priv_mod::{};`, `Self(...)` tuple-struct constructors with private fields, and private
re-exports / restricted `pub(in ...)` visibilities: E0364, E0365, E0603), private struct/union
fields in literals, record updates, and patterns (E0451, including `Box { 0 }`), private inherent
methods and associated constants/functions (E0624), item-kind and namespace resolution mismatches
in trait, type, and value positions (E0404, E0573, E0423, E0425, including `expected trait/type/value`,
tool modules, `alloc::...` without `extern crate alloc`, edition-2015 `core::...`, edition <2021
`TryFrom`/`TryInto`/`FromIterator`, `std::f32`/`f64` constants, `::local_mod::...` in edition 2018+,
cyclic imports, invalid macro path imports, single-segment `#[derive(::Unknown)]`, and private items
filtered from glob re-exports), undeclared and unreachable loop/block labels with macro hygiene
(E0426, E0767), edition-2024 `panic!`/`unreachable!` ambiguity, generic parameters of an enclosing
item used in a nested one (E0401), local variables, parameters, or `self` of an enclosing function
or block captured by a nested `fn` or `impl` method (E0434) or used in a `const`, `static`,
`const { ... }` block, array length, repeat count, or enum discriminant (E0435), traits written as types without
`dyn` since edition 2021 (E0782), private fields read outside their module (E0616), fields named
on raw pointers, `str`, arrays and slices (E0609, or E0615 for a std method name),
`break`/`continue` outside a loop or inside a closure (E0268, E0267), tuple struct constructors
with private fields used outside their module (E0603, E0423, E0532), names that two glob imports
provide with different items of the crate (including type aliases, edition 2015 crate-root `use *;`,
first/intermediate import segments, and edition 2018+ uniform-path conflicts with macro-expanded
modules or glob imports), used in a path, pattern, struct literal or import
(E0659), associated types named through a concrete type without a trait (`S::Ty`, `<S>::Ty`,
`Self::Ty` in an inherent impl, `<dyn Tr>::X`, `<&T>::X`, `Trait::X`, `S::A {}`, `f32::consts::PI`: E0223),
explicit calls to `Drop::drop` (`x.drop()`, `Drop::drop`, `<T as Drop>::drop`: E0040), calling or
referencing trait associated items without specifying the impl type (E0790), missing associated
types on traits, `Self`, or type parameters (E0220), and multiple non-auto traits in trait objects
(E0225).

## Items

Generic arguments in the wrong order or kind (`G<u8, 'a>`, lifetime elision mixed with explicit
lifetimes, type-vs-const parameter mismatches, and method turbofish: E0747), `'_` and `&` without a lifetime in
bounds and where clauses (E0637), ambiguous methods and associated items across in-scope traits,
supertraits, blanket impls, autoderef steps, `dyn Trait` inherent/trait impls, generic type
parameters, and `Type::item` / `<Type>::item` paths (E0034),
generic arguments where none are allowed (on a module, builtin type, type parameter, `Self` or a
local variable: E0109), associated item constraints on a type that is not a trait (`Vec<u8, Item
= u8>`: E0229), `impl Trait` outside function signatures (in fields, consts, statics, `fn`
pointers, `Fn` bounds, closure parameters, casts, paths and `let` types: E0562), generic and
lifetime argument counts (E0107) of user items, generic associated types (in projections
`Self::A`/`<T as Tr>::A`, associated-type bindings `T: Tr<A = ...>`, and struct paths
`T::A::<u8> {}`), and common std types and traits (`Fn`/`FnMut`/`FnOnce` included, allocator
parameters included), parenthesized type arguments on non-traits (`Box<Bar()>`: E0214), also
written on UFCS trait paths (`<T as Tr>::m`), on the type segment of a value path
(`Foo::<A, B, C>::new()`, `L::<'a>(..)`) and as turbofish on user functions, trait/inherent
associated functions, methods of a typed or untyped-integer receiver (`S::f::<u8>()`,
`A::foo::<S>()`, `().m::<()>()`, `1.bar::<i32>()`, early-bound lifetime turbofish, and inherent
integer methods like `i8::checked_sub::<true>`), but not of a name
bound by an import that fails to resolve (only its E0432 is reported), missing lifetime
specifiers (E0106, including trait/impl/type-alias/fn-pointer/struct/enum contexts),
reference-outlives-data WF bounds (E0491, respecting ADT-definition implied outlives),
explicit type-outlives-lifetime bounds (E0309), GAT lifetime outlives bounds (E0478), missing
trait items (E0046), impl items the trait lacks or declares as another kind (E0407, E0437,
E0438, E0323-E0325), impl methods (for both user traits and prelude std traits) whose `self`
declaration or receiver type (`self` vs `&self`/`&mut self`/`self: Box<Self>`/`Pin<&mut Self>`),
parameter count, type parameter count, const generic parameter types, safety (`unsafe fn`),
`async fn` against a concrete non-`impl Trait` return type, or parameter and return types
(including defaulted trait type parameters, impl associated types, reordered method type
parameters / APIT `impl Trait`, omitted `()` return types, and outer RPIT wrappers) differ from
the trait's (E0185, E0186, E0050, E0049, E0053), impl methods and generic associated types with stricter trait,
`Sized`, lifetime-outlives, type-outlives, or projection-outlives requirements than the trait
declares (E0276), impl well-formedness cycles (`where Self::A: ...` on an associated type of the
trait being implemented), directly recursive associated types (`type A = <S as Tr>::A;`), empty
self-referential struct/enum `where` predicates (`where Self: ;`), inductive blanket-impl cycles,
and inference occurs-check cycles (`f = Box::new(f)`) (E0275), unconstrained impl type, const, and lifetime parameters (including projection-only parameters:
E0207), manual `impl Copy` over non-`Copy` fields (E0204), missing required items in std trait impls
(E0046), additional unstable feature gates (non-`Fn` parenthetical trait syntax,
`#[unstable_feature_bound]`, `std::range` `.remainder()`, macro expression attributes, and
`impl async`/`const` bounds: E0658), unused type parameters in free type aliases (E0091), forward/self-referencing generic defaults
(E0128), inherent impls on foreign or non-nominal types (E0116, E0118), `Drop` impls on non-local
or non-ADT types (E0120), `_` placeholders in item signatures (E0121), trait impl method lifetime
parameter mismatches (E0195), uninferred trait associated types (E0212), explicit trait-object
lifetime bounds (E0228), impl associated constant type mismatches (E0326), unspecified `Self`-default
trait object type params (E0393), missing associated items in `<T as Trait>::Item` (E0576),
unconstrained HRTB lifetimes in associated type bindings (E0582), `impl Trait` capturing higher-ranked
lifetimes (E0657), implicit elided lifetimes in impl headers and `async fn` (E0726), type-outlives
parameter bounds (E0310, E0311, E0477), and expanded trait/WF checks (E0277, E0275, E0271, E0391), conflicting
impls (E0119, including duplicate std `#[derive(...)]` and derive-vs-impl conflicts, bounded and
blanket impls whose bounds may both hold via downstream fundamental types (`&`, `&mut`, `Box`, `Pin`),
upstream foreign traits, std auto traits, associated-type projections and equalities, or recursive
bound cycles, and impls overlapping core's `From<T> for T`, `Into<U> for T`, or `DerefMut for Pin<P>`), names defined
twice in one scope's namespace or enum (E0428), imported twice into it (E0252) or both imported
and declared (E0255), generic parameters (E0403), fields (E0124) and impl items (E0592, E0201)
declared twice (E0592 including overlapping generic/const-generic/concrete inherent impls, E0201), a name bound twice in one pattern (E0416) or parameter list (E0415), or-pattern
alternatives not binding the same names (E0408) or with mismatched binding modes (E0409),
entry-point `main` signature checks (E0131, E0580, E0646, E0752), `#[link]`/`#[forbid]`/lint/tool
attribute checks (E0452–E0454, E0459, E0538, E0539, E0648, E0710, E0737, E0754), `Copy`+`Drop`
conflicts (E0184), `Drop` specialization and extra bounds (E0366, E0367), polymorphic recursion
drop-check overflow (E0320), non-structural/invalid pattern and enum/union checks (E0023–E0030,
E0044, E0045, E0060, E0062, E0071, E0081, E0084, E0130, E0158, E0161, E0170, E0197, E0199, E0200,
E0206, E0221, E0224, E0227, E0254, E0260, E0262, E0321, E0370, E0371, E0390, E0411, E0436, E0512,
E0527, E0528, E0531, E0561, E0566, E0571, E0574, E0579, E0581, E0593, E0641, E0642, E0644, E0666,
E0690, E0692, E0695, E0696, E0719, E0730–E0732, E0735, E0740, E0745, E0751, E0764, E0769, E0770,
E0777, E0783, E0792–E0794, E0799, E0800, E0804), type and lifetime parameters a struct, enum or
union never uses (E0392), trait objects of traits that are not dyn compatible (E0038, including
`dyn AsyncFn`/`AsyncFnMut`, C-variadic methods, non-dispatchable `self` receivers, method and
associated-type bounds or non-supertrait trait `where` clauses mentioning `Self`, supertrait
arguments or defaults mentioning `Self`, non-supertrait `<Self as Tr>::Assoc` projections, `dyn`
types in `where` clauses, and bare trait objects in editions 2015/2018) or that
leave associated types unspecified (E0191, including inside `type` aliases, std traits such as
`Iterator`/`Deref`/operator traits, shadowed or ambiguous supertrait associated types, distinct
generic supertrait instantiations, and supertrait bindings mentioning `Self`), unboxed `dyn Trait` return types on functions with a
body and closures (E0746), calls of functions not declared `const` in
constants, statics, const blocks and `const fn` bodies (E0015, including closures, function
pointers, non-const trait associated functions, `for` loops, formatting macros, and non-const
deref coercions), `const fn` in traits and trait impls (E0379), compile-time destructors in
constants, statics, and `const fn`s (E0493), interior-mutable constant references (E0492),
recursive opaque `impl Trait` return types (E0720), lifetime inference failures across `for<'a>`
bounds (E0803), malformed built-in attribute argument counts (E0805), constants, statics, enum
discriminants and array lengths whose evaluation panics, recurses without end, or hits const-eval
UB (E0080: `assert_unchecked`/`unreachable_unchecked`, out-of-range integer/char radices,
uninhabited values, dangling/out-of-bounds/freed/unaligned/immutable-provenance pointer accesses,
reading uninitialized `MaybeUninit`/union bytes, invalid `bool`/`char`/null-ref/vtable/oversized-slice
values, pointer-to-int transmutes, oversized layouts, const-block/pattern evaluation failures,
writing a static's initial value or reading a `static mut`/self/extern static), recursive
un-indirected type definitions (E0072), array lengths that need the layout of the type they are in
(`struct Foo { b: [u8; size_of::<Foo>()] }`), cyclic constants and associated constants,
supertrait and implied-bounds cycles (`trait A: A {}`, `trait B: A<T: B> {}`), trait default
type-parameter cycles (`trait Foo<X = Box<dyn Foo>> {}`), supertrait and generic-bound
associated-type self-reference cycles (`trait T: Iterator<Item = Self::Item> {}`,
`fn f<T: Tr<A = T::B>>() {}`), and enum discriminant struct-literal cycles (`V3 = Self::V1 {} as u8`)
(E0391), derives over fields that lack the trait
(E0277, E0369, E0204).

## Types

Unification-based inference over function bodies (std methods typed from `interp/std_sigs.rs`,
including the inherent methods of integers and floats,
iterators as one `Iter<Item>` type with their producers and common adapters, ranges iterated or
called on as iterators over their start's type, range expressions of the std range types,
`write!`/`writeln!` results as `Result<(), _>` and `T::from(x)` on a primitive as `T`; it runs
first, and the other checks take the
inferred type of each binding and method-call result they cannot type themselves, such as types
fixed by later uses or iterator chains), with mismatches in annotations, arguments,
returns (also a value returned from a `-> !` function), operators, conditions (an assignment
`if Some(_) = x` is `()`) and patterns, block-like expressions expected to be `()` (a statement
without `;` before the end of its block, or a unit function's tail) that give a value: a block's
tail (also `unsafe`/`const` blocks), each `if`/`else` branch, a `match` whose arms agree on a
type, array lengths that are not `usize`, enum
discriminants of another type than the repr, arguments fixed by a turbofish or by the only impl
of a bound trait (`T: Convert<U>`), or by an earlier argument of the same type parameter,
`r.clone()` on `&X` where X has no Clone (a user type without a Clone derive or impl, a type
parameter without a Clone bound, a slice, a derived Clone whose type argument lacks it): the
value is `&X`, also expected as the function's own type parameter (`fn f<T>(t: &T) -> T`),
distinct closure types, distinct fn item types (`eq(foo, bar)`, `f = bar` after `let mut f =
foo`; branches and array elements meet as a fn pointer), trait functions called through a type
parameter (`T::identity(())` with Self the rigid T), closures and fn items where a type parameter
of the enclosing function is expected, the `impl Trait` result of a non-generic function (or
sibling trait-impl method / RPITIT / `async fn` / `async {}` block, including distinct opaque
types and `.await` outputs) used as a concrete type (`let x: i32 = produce();`), argument-position
`impl Trait` parameters treated as distinct rigid type parameters, returned values of an
`impl Trait` function that differ from the first one (which fixes the hidden type), fn-pointer
ABI and `unsafe` mismatches (including inside generic type arguments and `&fn_item` vs `&fn()`),
coercions to `!` or raw pointers, struct-update base types, const-generic array length mismatches
(including in slice patterns), destructuring assignments (`(x, y) = &(1, 2)`), `assert_eq!`/
`assert_ne!` and ordering/equality comparisons on single-impl types, const/unit/byte-string/`&mut`
patterns, generic type parameter defaults in type positions, a concrete value returned as an
associated type nothing fixes (`fn f<T: Tr>() -> T::Out {}`, `Self::Out` in a trait's default
method), and closures that capture locals where a fn pointer is expected, `&`
patterns on values that are not references, range pattern endpoints of another type, range
expression ends of two types (`0u32..10i32`), string literal patterns against `&&str`, loop
bodies whose tail has a value, literal const generic arguments of the wrong type
(`generic::<{ true }>()` for a `u32` parameter), tuple patterns against a scalar, a tuple of
another length or a type that is not a tuple (`String`, `Option`, a user struct), sub-patterns of
struct patterns and of array or slice patterns against the field or element type,
or-pattern alternatives binding a name at different types, and an `if` without
`else` whose block has a value (E0317 or E0308 by position, as rustc decides) (E0308,
E0317, E0369, E0277 for operators), a bare `return;` in a function that returns a value
(E0069), `sum`/`product` into a number from items that are not that
number or a reference to it, `?` on an `Option` in a function returning `Result` (or the reverse),
`{}` and `Display` bounds on types without `Display` (`()`, `Vec`, `Option`, maps, `RefCell`, ...),
and `for` over an unsized slice (`v[1..]`) (E0277), operators on user types, generic type
parameters, references, and containers without the required operator trait impl or bound (including
unsatisfied generic impl bounds, `assert_eq!`/`assert_ne!`, const-eval binary ops, `Rc`/`Arc` and
`dyn` derive checks, and `bool`/`char` non-logical ops)
(E0369, E0368 binary assignment ops without `*Assign`, also on std types std gives no operator: arithmetic on `Vec`, `Box`, `()`, `Option`,
`&str`, `&&{integer}`, `String` except `+`; `==` on fn items, closures and containers of types
without `PartialEq`), `!` and unary `-` on a user type with no `Not`/`Neg` impl (E0600),
indexing a `Vec`, array or slice by an integer type other than `usize` (E0277; a negated literal
index is rustc's "negative integers cannot be used to index", which has no code), missing
methods and associated items (also on trait objects whose traits do not declare the method, on
`()`, on primitives, `u32::XXX`, `<i32>::ID`, `Vec::<Q>::mew()` and `Option::Nothing` on
Vec, String, Option and Result, on type parameters,
`T::Item` as a value, and in patterns, `Foo::Missing()`, `S::B {}`), associated functions
without `self` or constants called as methods (`a.new(1)`, also a user trait's on `i32`),
`as_ref`/`as_mut` on a scalar, methods on a value of type `!` (`break.push(1)`)
other than those of the traits `!` implements, `.clone()` on a std container whose contents are
not Clone (`Vec<R>`, `Option<R>`, `(R, u8)`) or on a `Box<dyn Trait>`, methods whose explicit
self type (`self: Box<Self>`, `self: &&A`) the receiver cannot reach, trait methods whose trait
is not in scope, methods none of a type
parameter's crate-trait bounds provide, and derived or inherent methods whose derive or impl
bounds the receiver's type arguments break, `cloned`/`copied` on an `Option`/`Result` of a
non-reference, methods no integer type has on an untyped integer, a user trait's method on a std
type none of the trait's impls covers (`().f()`, `1i32.f()` with only `impl Tr for u8`), and
methods other than the Fn-trait and Clone ones on a fn item or constructor (`foo.bar()`,
`Some.x()`), raw pointers, opaque `impl Future`, `MaybeUninit`/`LocalKey`, `RangeTo` iterators,
`Option`/`Result::as_deref` on primitives, `HashSet` methods lacking `Eq`/`Hash`, `Pin<&T>` vs
`Pin<&mut T>` receiver mutability mismatches, `self` inside trait default methods, APIT (`impl Trait`)
receivers, blanket/generic trait impls whose bounds are unsatisfied, user ADTs implementing only
known std traits (`Iterator`, `Drop`, `Future`, ...), `impl dyn T` methods on primitives,
`&[T]`/`&str` ref-only methods on `Vec`/`[T; N]`, `<Self>::Assoc`/`T::Item` associated types in
value position, `<&[T]>::iter`, and `Vec::contains` slice-only associated functions, `RefCell`/`Mutex`/`RwLock` non-Deref wrappers,
edition <2021 `.try_into()`, `write!` into `String` without `fmt::Write`, `&dyn Trait.as_ref()`,
GAT blanket impl assoc-type mismatches, and const-generic impl mismatches, the closed-crate
ones only when every `use` of the file resolves (E0599), unsized values
(including by-value `?Sized` type parameters, `?Sized` explicit arguments to Sized parameters,
locals bound to `*x` of `str`, `[T]` or `dyn`, `*x` passed as a call argument or struct field
value (also of a struct whose last field is unsized or wrapped in `ManuallyDrop`/`UnsafeCell`/
`Cell`/`RefCell`/`Mutex`/`RwLock`), `?Sized` parameters and a trait's `Self`
given to ADT parameters, `union`/`enum`/non-last struct fields, or `#[repr(packed)]` bare `?Sized`
tail fields that need Sized, bare `impl ... + ?Sized` in fn params/returns, closure param/return
`Sized`, unsized assignment LHS/RHS, by-value `[a @ ..]` subslice patterns on `[T]`, unsized trait arguments and self types in impls of user
traits, unsized `extern` statics, std's `Path`, `OsStr` and `CStr` held by value, a generic
parameter not declared ?Sized bound to `str` or a slice through a reference argument or
turbofish (`foo("")` for `fn foo<T>(_: &T)`), `Option::<[u8]>::None`, and `self` by value in a
trait's default method when the trait does not imply `Self: Sized`), unsatisfied trait bounds
(E0277) of generic calls,
trait methods called through the trait's path (`Tr::f(x)`: Self is the first argument declared
`Self`, `&Self` or `&mut Self`), parameterized `Trait::<T>::method` calls, inherent associated
functions (`Type::new(arg)`), method turbofish `Sized` and `where`-clause bounds, and inherent method calls (type parameters and `impl Trait`
argument positions judged by their declared bounds, untyped literals by every type they may
become, `fnItemDef`/`closureDef`/`futureDef`/raw pointers, tuple arity/element and array
length/element shapes, references and `Box`es by the impls written for those shapes (`&S` needs
`impl Tr for &S`, not `for S` or `for &mut S`, and `impl Tr for &S` does not cover `S`; explicit
type arguments the argument coerces to take its place), `Option`/`Result`/tuples/arrays by their
contents, parameterized user traits `Trait<Arg>`, and std traits `Iterator`, `IntoIterator`,
`Future`, `Termination` (including crate-root `fn main() -> Ret`), `GlobalAlloc` (on
`#[global_allocator]` statics), `Neg`, `Deref`/`DerefMut` (including `Pin<&T>` and
`Pin<&mut !Unpin>`), `io::Read`, `io::Write`, and `error::Error`), RPIT (`-> impl Trait`) body
and RPITIT concrete return-type checks, unsizing coercions and `as` casts to concrete `dyn Trait`,
trait generic parameter WF in `impl Trait<Args>` and `where` bounds, `dyn Trait<Assoc = T>` and
GAT impl/argument bounds, type-alias/struct-literal/tuple-ctor WF bounds, `dbg!` `Debug` checks,
slice/array/`Vec` indexing by `&usize`/non-index types, `unsafe fn` passed to `Fn*`, `collect()`
into arrays/slices/mismatched `Vec<T>`, negative literals in unsigned `RangePat`,
`Option::unwrap_or_default` `Default` bounds, `Try` (`?`) on futures/`Vec`, of the `Pattern` argument of str
methods (an owned `String`, a number, a bool or a `&char`: `s.contains(owned)`,
`s.strip_suffix(b'\n')`), of values that are certainly not callable where an `Fn`-trait bound
asks for a closure (`call(4)` with `F: FnOnce()`, `x.or_else(4)`, `opt.map(Bar)`), of
conversions into user types none of whose `From` impls (nor a
user `Into`) takes the source (`let b: Bar = foo.into();`, `Target::from(1u8)`, an `impl
Into<Tuple>` argument), of std methods whose element type needs a comparison trait
(`v.sort()` and `binary_search` need `Ord`, `contains` `PartialEq`, `iter().max()`/`min()`
`Ord`; `dedup` without `PartialEq` is E0599), of radix and exponent format specs on
non-numbers (`{:X}` of a `str`, `{:x}` of a float), of user types' parameters where the types
are used, of impls' supertraits and associated types, of `<T as Trait>::X` projections, of
concrete parameter defaults (`T: Copy = String`), associated type bindings (`T: Tr<Out = u32>`,
also on supertraits, untyped integer literals, generic parameters, opaque `impl Trait` values,
generic impls, single-blanket-impl where clauses, return-position `impl Trait` bounds including
`Iterator<Item = X>` and unconstrained projections `T::Assoc`, impl associated-type bounds
referencing `Self::Assoc`, std `vec::IntoIter`/`Iterator::cloned`/`copied`/`Deref<Target = ...>`,
trait-object (`dyn Trait<...>`) associated-type and supertrait projection bounds, struct/value-path
and `<T as Trait>::method` impl where-clause assoc bounds, compound/recursive blanket where-clauses,
GAT assoc bindings, `async fn`/`impl Trait` fn-item coercions to `Box<dyn Fn*>` or struct `Fn*`
fields, closure `-> !` return mismatches in `or_else`/`and_then`, iterator `.chain(...)` item
mismatches, and `async`/self-returning closure return types against `Fn`/`FnMut`/`FnOnce` bounds)
that the selected impl or bounds
contradict (E0271) and of `[x; n]` repeats needing `Copy`, `for` over
non-iterables (scalars, strings, `&&Vec`, user types without the traits, ranges without a
start), `.await` on `()` or a shared reference, arithmetic with a `()` operand (E0277), argument
counts (E0061, including user inherent methods, std iterator/collection methods, function pointers,
and enum variants; E0057 for `Fn*` trait call arity mismatches), non-indexable receiver indexing
(E0608), invalid field accesses on `!`/type parameters/`offset_of!` (E0609, E0615), dereferencing
non-dereferenceable types (E0614), invalid C-variadic argument types (E0617), methods on ambiguous
numeric types (E0689), missing match arms (E0004, by pattern-matrix usefulness, also an empty `match`
on a type that has values, such as `bool`, `()`, `Option` or any reference, and a match on an
untyped integer literal, which is `i32`) and refutable bindings
(E0005, including `let` bindings, function/closure parameters, and `for`-loop patterns), slice and
array pattern mismatches against non-slice types or wrong lengths (E0529), invalid pattern item kinds
(`C(_)` on a constant, `E::B` on a tuple variant, a struct variant as a tuple, or non-struct/variant
tuple patterns: E0532, E0164, E0533), invalid assignment targets (E0070) and compound-assignment
left-hand sides (E0067), mutating match-bound values in match guards (E0510), moving out of fixed
arrays by index (E0508), unsafe operations outside `unsafe` blocks/functions (E0133), or a plain binding named like a
static, tuple struct or tuple variant (E0530), `as` casts rustc rejects (E0605, E0606, E0604, E0054, E0607 thin-to-wide pointer casts, E0620
casts to unsized types: non-primitive casts including `()`, `!`, non-unit-only enums, casts to references or
function pointers, capturing closures or mismatched `fn` items cast to `fn` pointers; invalid casts
including float/pointer, unit-only enum/pointer, integer to wide pointer, `&T as *mut U`, and
mismatched `&T as *const U`), closure and function argument types that clash with an `Fn`,
`FnMut`, `FnOnce`, or `AsyncFn` bound (including std methods like `Iterator::map`, `Option::and_then`,
`Vec::sort_by`, tuple-variant constructors, and conflicting multiple `Fn` bounds: E0631), calls of values that are not functions (E0618), and values whose type nothing can fix,
such as an unused `let v = Vec::new();`, `let x = [];`, `let x = vec![];`, a never-assigned `let
x;` or a bare `[];`, also behind `&`, in a tuple pattern, an annotation with `_` (`let x: Vec<_>
= Vec::new();`) or a `for` loop, also when its only use is `let _ = v;` or argument-less std
methods bound to a name never used again (`let v = &[]; let it = v.iter();`), calls and struct
literals whose inputs are generic unit values (`B(PhantomData)`, `S { o: &None }`), a
`Default::default()` binding whose first use is a field
access, index or method call (`x.0`), and calls of a function whose type parameter no parameter,
return type or other parameter's bound mentions, without a turbofish (`foo()` with
`fn foo<X>()`, also an associated function's own parameter, through `Self::` too), or of an
associated function taking no `self` whose signature mentions neither `Self` nor an unbounded
impl parameter, called through the type without arguments (`Ty::new()`, also through a type
alias), unconstrained const generic parameters (`E0284`, including in `[T; N]` return/field types
and `str::parse()`), unconstrained method/closure parameters (`|_| {}`, `async |_| {}`,
`with_closure(|x: u32, y| {})`), wildcard pointer casts (`(ptr as *const _).read()`), `sum()`/
`product()` without a target type, `Default::default()` in `panic!`/format/isolated trait-bound
arguments, ambiguous multi-impl generic trait methods, and `_` placeholders in trait associated-fn
paths (`<T as Tr<_>>::m()`) (E0282, E0283 when a trait bound makes the choice ambiguous, or E0284
for const/type annotations).

## Threads

`Send`/`Sync`/`Unpin`/`UnwindSafe`/`RefUnwindSafe` bounds of generic calls, shared statics,
`Pin::new`/`Pin::get_mut`, and `trait Foo: Send` impls, and closures
passed to `thread::spawn` or a `Send` bound that capture such a value (including non-`move`
closures capturing `!Sync` locals by shared reference), given a type that
certainly lacks them (`Rc`/`Arc`, raw pointers, `Cell`/`RefCell`/`UnsafeCell`/`OnceCell`,
`MutexGuard`, `fmt::Arguments`, `PhantomPinned`, unconstrained type parameters / APITs,
structurally through fields and containers; allowing `Mutex`/`RwLock`/`AssertUnwindSafe` for
unwind safety) (E0277).

## Regions

A reference returned, pushed into `&mut Vec<&'r T>` or a `mut v: Vec<..>` parameter, given to a
`let` whose type annotation names only the signature's lifetimes (`let _: Co<'long> = c;`), or
assigned through `&mut` or into a (possibly nested) field of a struct parameter (including mutable
slice reborrows like `&mut b.buf[..]`), from a parameter (including tuple-destructured parameters
and anonymous lifetimes inside ADT parameters) whose lifetime does not outlive the target's (E0621
when an anonymous non-`self` parameter lifetime conflicts with a named non-`'static` lifetime, and
rustc's "lifetime may not live long enough" otherwise). Returned values are compared structurally:
through tuples (also tuple expressions), covariant std containers (`Option<&'a T>`), simple
`dyn Trait` objects (with `&'r dyn Trait`, `Box<dyn Trait + 'a>` unsize coercions and casts,
closure unsizing `Box::new(move || ...)`, and RFC 599 `T: 'a` object-lifetime defaults), raw
pointers (`*const`/`*mut` coercions, casts, and comparisons), function pointers (including
higher-ranked `fn(&T)` vs `fn(&'a T)`), user types with lifetime or type parameters (each one's
variance computed from the fields, including through type aliases and `Cell`-like / raw-pointer
std containers: covariant, contravariant through fn pointer arguments, invariant behind `&mut`,
`*mut`, and `Cell`-like types; fields read through `y.b` with the struct's regions), struct
literals and tuple-struct or variant constructors (including `Self { .. }` and standalone
where-clause checks), associated constants (`T::C`, `<Foo<'a>>::C`), early-bound method calls
and receiver/argument/where-clause region constraints (respecting covariance for `&'a self` on
inherent ADT methods), turbofish `'static` bounds, and `let` binding type-annotation WF and
initializer flows. A reborrow (`&mut **p`, `&mut *p.f`) lives no longer than each `&mut` dereferenced
to reach it since the last shared one. Elided result lifetimes of methods are the receiver's when
it holds a reference to `Self` (`&self`, `self: &S`, `Box<&S>`, `Pin<&S>`), also in `async fn`s.
A call's result keeps the borrows its signature passes on: `f(&mut y)` with `p: &'a mut &'b T`
returning `&'b T` keeps what y borrows, not y itself. A closure returning its parameter typed `&T`
with an elided lifetime (also in a tuple, or reborrowed through it: `&x[1..]`), written so in an
unannotated `let` or given by the callee's bound `F: Fn(&T) -> B`, is rejected at the result. A
closure bound by an unannotated `let` with a parameter type left to inference, passed where
`Fn(&T)` needs every lifetime, is rejected at the call ("implementation of `Fn` is not general
enough"), as are higher-ranked trait bounds (`for<'a> ...`) satisfied only by a `'static` impl,
an impl that conflates distinct bound or free lifetimes, an impl with outlives constraints on a
bound lifetime, a non-higher-ranked vs higher-ranked `fn` pointer mismatch, or an `Fn`/`FnMut`
return mismatch ("implementation of `Tr` is not general enough"), and impossible higher-ranked
outlives bounds (`where for<'a> &'a T: 'static` / `'free`: "higher-ranked lifetime error").
Return-position `impl Trait` (also in tuple returns and `async fn`s) whose hidden type
captures an input lifetime not mentioned in its bounds (before edition 2024 outside trait impls)
or omitted from `use<...>` in any edition — through returned parameters, borrowing iterator
methods and adapters, closures capturing borrowed parameters, invariant containers, or multi-branch
`if`/`match` expressions whose lifetimes share no captured lower bound — is rejected (E0700).

## Closure kinds

Closures bound to a local and passed where `Fn` or `FnMut` is required although their body makes
them only `FnMut` (writing a capture) or `FnOnce` (moving one out) (E0525), and non-`FnOnce`
closures whose return value lets a captured variable escape (`&mut cap`, a nested closure or
`async` block borrowing a capture, a nested `move` closure capturing a borrow of a capture, or a
lazy iterator adapter borrowing a `move`-captured variable: "captured variable cannot escape
`FnMut` closure body").

## Escaping closures

Closures that outlive the function but borrow its locals (E0373): a non-`move` closure, returned
(directly or boxed) or passed to `thread::spawn` or a `'static`-bounded parameter, that
certainly captures a local by reference (reported only in bodies that type-check).

## Ownership

Use after move (E0382), including receivers of methods taking `self` (user, bound-trait and
listed std methods), closures that write their captures (not `Copy`), values moved in a branch,
in a previous loop iteration (also a move followed by `continue`, which also leaves the loop maybe
moved; reported once, at a use after the loop, else an earlier use in it, else the move), by an
earlier operand of the same expression (`(x, x)`,
`f(s, s.len())`, `take(g) + take(g)`, `[u, u]`; a `move` closure capturing a moved value is
reported at the closure), by an earlier call of an `FnOnce` closure (including closures returned from `FnOnce`-only generic
functions and `FnOnce`-bounded type parameters) or as the value of a block
(`{x} + &x`, `x;`, `{x};`, `&{x}`; a borrow of a moved value is reported at the `&`), moves of
`&mut T` locals in non-reborrowing positions (statement values, untyped `let r2 = r;`, `for _ in r`,
`.await`, generic `T` call arguments, and `drop`/`forget`), moves of `Range`/`Sender`/`Receiver`/
`Pin<&mut T>` and `#[derive(Copy)]` user types with non-`Copy` type arguments, by a closure written
earlier (a `move` closure moves the non-`Copy` or `&mut` locals it mentions, including in macros
and pre-2021 field projections; a plain closure those it uses by value, `|| x`, `|| drop(s)`,
`|| { x; }`, or by-value slice patterns), by struct record update (`Foo { a, ..f }`) moving
unmentioned fields, by single-arm irrefutable `match` patterns (including array/slice and or-patterns),
by a by-value `name @ sub` binding whose
`sub` binds a non-`Copy` part by value (`let a @ (b, c) = (U, U);`; with a `ref` binding in `sub`,
or `ref name @ sub` moving or conflicting in `sub`, rustc reports errors without a code, as gorust
does), by `dbg!(x)`, by a `for` loop over the
value seen by its body, moves in a match guard (seen by the later arms, also through a binding of
the moved scrutinee, and by an or-pattern's later alternatives), uses of a field moved out of a
local or of the partially moved local itself in straight-line code (`let y = x.0; x.0`,
`take(s.name); &s`; also the parts a destructuring `let` binds by value, array elements by
constant index, `let [x, ..] = a; let z = a;`; moving a union field moves the whole union), moving
out of a borrow, raw pointer (`*const T`/`*mut T`), an index (of a `Vec` or slice, a std map, or a
user type's `Index::Output`; also destructured by value, `let (a, b) = v[0];`), an `Rc`/`Arc`/
`Ref`/`RefMut`/`MutexGuard`/`RwLock*Guard`/`LazyLock`/`Pin` or user `Deref` wrapper through a
`self` method of its contents (`Rc::new(v).into_iter()`, `Ref::map(..)`), a static item
(`test(BAR)`), `#[repr(packed)]` derives, a `&x` / `&mut x` (including nested `&Some(y)`,
`&(X(a), X(b))`) or slice (`&[hd, ..]`, E0508) pattern binding a non-`Copy` referent (`for &a in
v.iter()`, `fn f(&s: &String)`), a pattern binding a non-`Copy` part out of a place behind a
reference or overloaded `Deref` (`match *s { S(v) => v }`, `let X(t) = *s;`), a `mut`
binding under default binding modes (`let (a, mut b) = p;` with `p: &(String, String)`; from
edition 2024 any such `mut` is an error), a match guard's bindings (including `ref mut` bindings
and closures in guards: `A(v) if { drop(v); false }`)
or a captured local (including partial field moves and nested `move ||` captures) in a closure
written where `Fn`/`FnMut`/`AsyncFn`/`AsyncFnMut` is required (a bounded argument,
`impl Fn`, `Box<dyn FnMut>`; also its value, `move || x`) (E0507), moving a field out of a type
implementing `Drop` (E0509), mutability (E0384, also an immutable `let x;` assigned where an
earlier assignment may have run, on one path or in a loop body that runs again; E0596, E0594
including writes and `&mut` borrows through an index of a `HashMap`, `BTreeMap`, or `Index`-only
user type, overloaded `IndexMut`/`DerefMut`/compound-op assignments, assignments
through `&` references and `*const` pointers and to immutable statics (without inner `&mut`
upgrading immutability), `&raw mut` of immutable/`&`/`*const` places, `&mut &T` / `&mut Pin<&T>`
deref coercions to `&mut T`, E0596 including `&mut self` methods through a `&` reference (also to a
trait object, non-place `&T` receivers, `Pin` over `!Unpin`, or to a `&mut` field reached
through `&`, which stays shared; respecting `&File`'s `io::Write` impl and `Pin::get_mut(self)`),
on a `Box` bound without `mut`, calls of `FnMut`/`dyn FnMut` closures or parameters through an
immutable binding or `&`, mutable borrows of `ref mut` bindings themselves (`&mut key`) or of
match-arm bindings in match guards, `ref mut` bindings behind `&` references or matching an
immutable local, implicit `&mut` argument reborrows, edition 2021 closure assignments behind `&`,
and data in an `Rc`/`Arc` or `Deref`-only wrapper), uninitialized use (E0381: a `let x;`
local used where some path leaves it unassigned, through `if`/`else` and `match` branches, the
right side of `&&`/`||`, `for` bodies and the `break`s leaving a `loop` or labeled block; a local
named in a macro call the checker cannot expand, such as `asm!`, counts as assigned), and borrow
conflicts within straight-line code (also a `&mut self` call whose argument or non-`move` closure
argument borrows its receiver, `self.foo(self.bar())`, `Self::foo(self, Self::bar(self))`, one
`&mut` local passed as both `&mut` and `&`, union fields aliasing each other, a field or method
reached through a user `Deref` impl, which borrows the whole base, overloaded `IndexMut`
assignments and compound assignments `v[0] += ...`, explicit `&mut T`/`&T` reborrows, output
parameter lifetime propagation (`&mut`/`&RefCell`), `async {}` block loans, `for`-loop iterator
move conflicts, `match`/`if let`/`while let` scrutinee `Drop` temporaries and `if let` guard
borrow conflicts, precise slice/array pattern `ref`/`ref mut` element/subslice loans, per-field
match ergonomics on `&mut Struct`/`&Struct`, loop-carried mutable borrows pushed into outer
containers, and a reference a `&self` method returns
through `c: &mut C`, which reborrows `*c`; destructuring `let`/`match`/`if let` patterns borrow
or use only the parts their bindings name; closures capture precisely the fields and places they
read or write, and what closures nested in them do; and
a function or method returning a lifetime-bearing type passes its loans on, including `dyn Trait`,
`Option`/`Result`/structs, edition 2024 `-> impl Trait`, and `Deref::deref`) and with the loans a `for` loop's
iterator holds for its body (`for x in v.iter() { v.push(*x) }`, also through lazy adapters; a
conflict followed by `break` or `return` is accepted unless the iterator implements `Drop`, as the
iterator is not used again) (E0499, E0502, E0503, E0505, E0506, E0521 for borrowed data escaping
outside a function, method, or closure via higher-ranked `Fn*` closure arguments, explicit `&T`
closure parameters pushed/assigned to outer variables or passed to `fn(&'static T)`, `move ||`
upvar cross-borrows, `'static`-requiring calls/casts/`Box<dyn Trait>` impls, and non-`'static`
`&dyn Error`/`&dyn Trait` method calls, E0515 / E0713 for references or lifetime-bearing values returned (directly,
via `?`, or from closures) borrowing locals, `ref`/`ref mut` parameter bindings, `for ref`
bindings, by-value parameters (also through an owned `Box`, `&*v`, `Self::Assoc` return types,
slice/ref match patterns, `match`/`if`/block loans, `Box`/`Rc`/`Arc`/`Pin`/`Cow::Borrowed`,
`(&x).clone()`, `cow.to_owned()`, lazy iterator adapters and `.collect()`, `Box<dyn Trait>`
borrowing methods, monomorphic closures, `format_args!`, immediate async closure calls, or
`Drop`-implementing field paths as E0713) and temporaries rustc does not promote: `&id(3)`,
`&mut 4`, `&DropUnit`, `&[x]` with `x` a local, `&T { s }`,
E0597, also borrows of a block's locals stored in an outer local (`r = &x`, `r = Some(&x)`,
`x.f = Some(&y)`, `*p = Some(&mut z.1)` into `&mut` with `'static` pointee or `Mutex`/`RwLock`
guards, `f = Foo { x: &a }`, through a holder `let t = &y; r = t`, `RefCell`/`Mutex`/`RwLock`
guards, `.await`, `.into()`, `move` closures, or a borrowing method chain
`s = line.split(' ').next().unwrap()`), overwritten across repeating loop back-edges, or pushed
into an outer collection (`v.push(&x)`, `v.extend(...)`) and
used after the block, self-referential/cyclic `Cell::set` on `Drop` types (E0597/E0713),
`&local` given to a field declared `&'static T` (`Foo { x: &a }`, `T(&s)`),
a used block (`let` initializer, call argument, assignment, `match` scrutinee, const/static
initializer, also each branch
of a used `if`/`match` and a nested tail block) ending in a borrow of its own local
(`let r = { let v = 1; &v };`, `&v[0]`, `v.as_str()`, `&a..&b`, `(&a, &b)`, `Mutex::new`/`mpsc::channel`
with `tx.send`), `static mut` reference assignments and calls to const/static `fn(&'static ...)`
items, `&local` or locals holding borrows given to a
parameter that only accepts `'static`/outer-lifetime values (`&'static T`, `&'a T` with `'a: 'static`,
`T: 'static`, `Box<dyn Trait>`, implied `'static` bounds from return-type WF / HRTB where-clauses /
blanket impls), returning locals or non-move closures from `-> impl Trait`, closures returning local
borrows to higher-ranked `Fn(&T) -> &U`, conditional `Copy` impls for `'static` types, a local
holding a borrow of another local matched by a pattern written with `'static`
(`let Foo::<'static>(z) = foo;`, `<() as Foo<'static>>::C`, also in match arms),
and `&local` forced to `&'static` or to a lifetime parameter of the function or impl,
including through explicit generic arguments (`take::<&'static u32>(&c)`, `A::<'a>::new(...)`,
`<A<'a>>::new::<&'a u32>(...)`, `drop::<&'a T>`, `S::<&'static u32> {
t: &c }`, `a.method::<&'a u32>(b, &c)`, `<&'a u32 as Tr<_>>::method(&a, ..)`, `<_ as Tr<&'a
u32>>::method(a, &b, ..)`, also called through a local bound to the path, `let f =
S::<&'static u32>; f(&c)`, and for locals of an enclosing function inside a closure) and
`Self(&c)` in an impl of `A<&'static u8>`, `A<&'a u8>` or `A<&u8>`), block tail expressions
whose temporaries outlive the block's locals before edition 2024 (a `RefCell` guard
`c.borrow().len()`, a `Drop` value `D(&t).end()`, `rows.map(...).next()`, or `write!`/`writeln!`),
edition 2024 block-tail temporaries, `pin!(...)`, `std::convert::identity`, `vec![&unpromotable]`,
`match` scrutinee `ref` bindings escaping the match, unpromotable `&'static` rvalues (raw/fn-ptr
comparisons and casts, raw-ptr derefs, union reads, interior-mutability consts, `&(&local)`),
and holders
dropped after the local they borrow whose destructor can see it (`let (h, x); x = ..; h =
Foo(&x);` with `Foo: Drop`, also inside `Rc`/`Arc`/`Box`/`Option`/`Vec`, a holder in an outer
block, or a user `Drop` collection's `push(&x)`)), following loans
through references, constructors and struct literals (`Some(&y)`,
`Wrap { p: &mut x }`), non-`move` closures (which hold loans of the locals they capture by
reference and borrow them where written), `ref`/`ref mut` bindings of a whole matched place,
holders whose type implements `Drop` or is a struct with such a field (live until their scope
ends), calls of functions returning references, and borrowing methods, precise per field and
through dereferences, with call arguments (including arguments that mutably borrow a method's
receiver place: two-phase `&mut self` receivers allow only shared reads, and `IndexMut` indexes
reading the indexed place), raw borrows and moves of non-`Copy` generic values (built-in indexing
projects, `Vec` indexing borrows the whole); type parameters (and `Self` in traits, `impl Trait`
parameters, and associated types `T::Assoc`/`T::Gat<'_>`) that must outlive `'static` or a named
lifetime `'a` (`&'static T` and user types requiring `T: 'static` in fields, annotations, body WF
paths, or trait-impl WF bounds, `&'a T` and `Ref<'a, T>` in impl associated types, trait `'static`
supertraits, `TypeId::of::<T>()`, `dyn Any`/`dyn Error` `is`/`downcast_*` methods, calls with
`T: 'static`, `T: 'a`, or `for<'a> T: 'a` bounds, `Box::new(v)` / `Box<T>` coercions to
`Box<dyn Trait>` / `Box<dyn Trait + 'a>` including closures, RPITIT, and `T::Item`, `Box<dyn Any>`
struct fields, `async fn` in traits returning `&'static impl T`, and `impl Trait + 'static` /
`+ 'a` return tails) (E0309, E0310); temporaries a later-used binding (or one
whose type implements `Drop`), assignment or pushed element still borrows through a call
argument (of a function or user method whose result carries the argument's lifetime: `&'a T`,
`Holder<'a>`) or an autoref'd receiver (`let p = id(&String::new());`,
`String::from("x").as_str()`, also `let r = &*id(&f());`, `let ref r = *id(&f());`,
`let &ref r = id(&f());`) or that a `&'static` annotation, a `&'static T` parameter or a
`T: 'static` bound borrows without rustc promoting them (`let x: &'static u8 = &id(3);`,
`&vec![..]`, `&(5_i32.wrapping_add(3))`, `st(&id(5))`, `let x = &id(3); bound(x)`) (E0716).

## Unsafe code

Unsafe operations outside unsafe code (E0133), including calls of std's unsafe inherent methods
and associated functions (`v.set_len(0)`, `x.get_unchecked(0)`, `String::from_utf8_unchecked(..)`)
and reads of union fields (field expressions other than a plain `=` target or `&raw` operand, and
patterns that bind or test a union field), reported, as rustc does, only in bodies that
type-check.

## Constants, patterns and attributes

Const generic parameters of a type other than an integer, `bool` or `char` (`const N: ()`,
`const N: &'static str`) without a feature. Generic parameters in const operations
(`[u8; N + 1]`, a parameter in two levels of braces, a named lifetime in a const argument), a
generic `Self` in an array length or const argument of
a type, casts of raw pointers and fns to integers in constant contexts (const and static
initializers, const fns, array repeat lengths, const blocks), constants used as patterns whose
value is not structural-match (a type without derived `PartialEq`, also nested in a derived one, or a
`Vec`/`String` built in it) or whose type has no `PartialEq` at all (`const N: Option<Bare> =
None`), lifetime parameters declared after type parameters, unknown attributes, malformed
input of built-in attributes (`repr`, `cfg`, `cfg_attr`, `inline`, `must_use`, `deprecated`,
`link`, `global_allocator`, `no_mangle`/`export_name` on consts or generic fns, `link_ordinal`,
`debugger_visualizer`, `ignore(...)`, `doc(...)`/`doc(alias = ...)`, `diagnostic::*`,
`macro_use(...)` on modules, wrong meta-list delimiters, duplicate `#[deprecated]`, empty
`#![crate_name = ""]`, invalid `#![crate_type]`, empty `#[cfg_attr(pred,)]`, arguments on traits
in `#[derive(...)]`, proc-macro crate export rules, word-only attributes, ...) (E0539, E0565), and built-in attributes on items they do not
apply to (`#[inline] struct`, `#[used] fn`, `#[repr(u8)] struct`, `#[repr(packed)] enum`,
`#![derive(..)]` at crate level, ...; `cold`, `must_use` on modules and `inline` on required
trait methods under `unused_attributes`). Only unsafe attributes (`no_mangle`, `export_name`,
`link_section`, ...) may be written `#[unsafe(..)]` (`#[unsafe(repr(C))]` is rejected), and in
edition 2024 they must be (earlier, under `unsafe_attr_outside_unsafe` or
`rust_2024_compatibility`). The value of a built-in key-value attribute must be a literal
(`#[doc = MyTrait]`); a macro call is expanded, except in the crate attributes read before
expansion (`#![crate_name = concat!(..)]`, `crate_type`, `recursion_limit`). Limit crate
attributes (`recursion_limit`, `type_length_limit`, ...) need a non-negative integer that fits;
a bad `recursion_limit` stops checking, as it stops rustc.

## Lints

`overflowing_literals`, `unknown_crate_types`, `ill_formed_attribute_input`,
`undropped_manually_drops`, `let_underscore_lock`, `deref_nullptr`, `invalid_null_arguments`,
`invalid_reference_casting`, and edition-2024 `static_mut_refs` (deny by default): integer and
float literals out of range (`let _: u8 = 256;`, `-129` as `i8`, `1e40_f32`), invalid crate types,
malformed attribute inputs, un-dropped non-`Copy` `ManuallyDrop`, `let _ = lock.lock()`, null
pointer derefs and invalid null/reference casts.

Lints made errors by `#![deny]`/`forbid` (also through `unused`, `warnings`, edition/compatibility
groups, and allow-by-default lints when explicitly denied or warned+denied): `dead_code` for
private items named only at their declaration and, in a crate whose modules are all inline, for
items (also traits, inherent methods, and `pub` items in binary crates) no live code reaches from `main`, the crate's exported
items and allowed or `#[no_mangle]` items (a trait impl is live code only once its self type and
its trait are; dead methods of one impl block are reported once), for variants no expression
constructs and for named, tuple, and private-module `pub` fields nothing reads (by name; derived `Debug`/`Clone` do not read,
other derives and `repr` types are not judged), `unused_variables`, `unused_mut` (`mut`
bindings, parameters and `mut self` never mutated through their own mutability; mutations
through a reference do not count, and anything the checker cannot see through counts as a
mutation), `unreachable_code` (after `return`, `break`, loops nothing breaks out of, diverging
`while` conditions, and calls of
`-> !` closures or awaits of `async fn -> !`; also an operand after a diverging one in a call,
tuple or binary operation, and the call, tuple, binary operation or `return` whose last operand
diverges; lint levels also apply from statement attributes),
`unreachable_patterns` (arms and or-pattern alternatives no value can reach, by pattern-matrix
usefulness against the unguarded arms before them, also over arrays of unsuffixed integers,
byte string patterns and constants whose value is built from literals, arrays and references),
`keyword_idents` (identifiers that are keywords of a later edition, `async`/`await`/`try`/`dyn`
in 2015 and `gen` before 2024, also in macro definitions and inputs, at the level the attributes
over each token give), `single_use_lifetimes` and `unused_lifetimes` (lifetime parameters of fns
and impls used once where elision could replace them, or never used; not for lifetimes declared
with bounds or used in generic bounds), `while_true`, `unsafe_op_in_unsafe_fn`, `unused_parens`
(also around types, statements, and array lengths),
`unused_unsafe` (unsafe blocks with no unsafe operation of their own, and blocks nested in a used
one, a block where the lint is allowed counting as used), `unused_must_use` (Result, borrows,
logical ops, arrays, tuples, `Pin`, RPIT, `#[must_use]` types and fns), the `nonstandard_style`
naming lints (including lifetimes and const patterns), `unused_imports` / `redundant_imports` /
`unused_import_braces` (imports of the main file's modules named nowhere else, `pub(super) use`,
empty `pub use mod::*`, anonymous non-trait `pub use T as _`, or, in a crate whose modules are all
inline, not named by their own module's code; lint levels of enclosing modules apply; traits excepted),
`unused_macros` / `unused_macro_rules`, `forbidden_lint_groups`, Unicode identifier lints
(`non_ascii_idents`, `uncommon_codepoints`, `confusable_idents`, `mixed_script_confusables`),
`missing_docs`, `missing_copy_implementations`, `c_void_returns`, `deprecated`,
`absolute_paths_not_starting_with_crate`, `bare_trait_objects`, `dyn_drop`, `unsafe_code` on
`unsafe extern`, `missing_unsafe_on_extern`, `internal_eq_trait_method_impls`,
`rust_2021_incompatible_closure_captures`, `non_shorthand_field_patterns`, `redundant_semicolons`,
`trivial_casts` / `trivial_numeric_casts`, `function_casts_as_integer`, `unconditional_recursion`,
`ambiguous_negative_literals`, `for_loops_over_fallibles`, `map_unit_fn`,
`irrefutable_let_patterns`, `overlapping_range_endpoints` / `non_contiguous_range_endpoints`,
`meta_variable_misuse`, `unknown_diagnostic_attributes` / `malformed_diagnostic_format_literals`,
`invalid_doc_attributes`,
`dangling_pointers_from_temporaries` (`.as_ptr()`/`.as_mut_ptr()` on a temporary `String`, `Vec`,
`CString`, `Cell`, ... outside a call argument of the same statement), `dropping_copy_types`,
`forgetting_copy_types`, `dropping_references`, `forgetting_references` (`std::mem::drop`/`forget`
of a scalar, tuple, array, `Option` or derived-`Copy` value, or of a reference),
`improper_ctypes`/`improper_ctypes_definitions` (types that are not FFI-safe in non-Rust extern
blocks, with pointees checked, in `extern "C" fn` definitions and in the parameters of
`extern "C" fn` pointer types of item signatures: `char`, tuples, slices and `str`, raw arrays
by value, `String`/`Vec`/`CString`/`CStr`, Rust-ABI fn pointers, `Option` without the nullable
pointer optimization, and user types without `repr(C)`/`repr(transparent)`; accepting `NonZero<T>`
and `Result<NonZero<T>, ()>`), and
`mismatched_lifetime_syntaxes` (functions whose output lifetime comes by elision from a `self`
reference or single input lifetime, written by name on one side and elided, `'_` or hidden in a
path on the other, or hidden in a path on one side and elided/`'_` on the other),
`impl_trait_overcaptures`, `refining_impl_trait`, `async_fn_in_trait`, `drop_bounds`,
`non_upper_case_globals` (including const generic parameters), `large_assignments` /
`variant_size_differences`, `explicit_outlives_requirements`, `coherence_leak_check`,
`async_closures` / `closure_returning_async_block`, `dangerous_implicit_autorefs` (range slicing
of dereferenced raw pointers), and non-code diagnostics for RPIT precise capturing (`use<...>`),
GAT required outlives bounds, zero-field unions, const pointer comparisons and const function-pointer
calls, `#[repr(packed)]` containing `#[repr(align)]`, non-`Send` futures across `.await`,
trait/impl lifetime signature mismatches, `Self: Sized` methods invoked on trait objects, casting
`Drop` enums to integers, struct patterns missing `..` for omitted inaccessible fields, `Self`
constructor on non-tuple/unit structs, `#![no_implicit_prelude]` missing prelude macros,
const patterns containing unions/`dyn`/NaN/non-integer raw pointers/fn pointers/non-structural
`Cow`/cyclic statics, and `self` outside methods or with invalid `self` parameter types (E0424, E0307), private types
leaking in public interfaces (E0446), lifetime name shadowing (E0496), `return` outside function
bodies (E0572), `await` outside `async` contexts (E0728), unboxed recursive `async fn` (E0733),
elided `main` entry points (E0601), `break_with_label_and_loop`, edition-2024 `static_mut_refs`,
`semicolon_in_expressions_from_macros`, expanded dropck/borrow/HRTB/macro/lint diagnostics
(E0381, E0382, E0509, E0521, E0594, E0597, and non-code errors), and exact-code refinements across
closure unique-immutable captures (E0500, E0501, E0524), `while`-condition `break`/`continue`
(E0590), orphan/Drop/Copy/trait-impl rules (E0117, E0120, E0183, E0184, E0195, E0210, E0366, E0643,
E0726), HRTB/lifetime/generic constraints (E0109, E0128, E0212, E0582, E0637, E0770, E0794),
struct/variant patterns & destructuring (E0023, E0026, E0027, E0029, E0030, E0158, E0170, E0559,
E0769), enum discriminants (E0081, E0600), attributes & lint overrides (E0452, E0453, E0518, E0539,
E0589), `assert!`/raw-pointer methods/compound-assign/casts/frontmatter (E0368, E0600, E0605, E0615,
E0658), bare `use {self}`/restricted module re-exports (E0365, E0431), and final-sweep checks
covering trait-object destructuring (E0033), partial-pointer const reads (E0080), coherence
overlaps (E0119), trait-upcasting/inference/dropck ambiguity (E0282, E0283, E0284),
block-tail/subtyping/closure/const-arg/assoc-bound mismatches (E0308), closure/projection/HRTB
outlives and lifetime bounds (E0309, E0373, E0478, E0621, E0700, E0713, E0716, E0803),
`HashSet` operator/method bounds (E0369, E0599), `no_std` `alloc` imports & edition-2018+
unresolved global crate paths (E0432, E0433), uninhabited/cfg/HRTB borrowck and indexing
(E0503, E0506, E0507, E0608), macro-in-attribute/lifetime/normalization non-code errors, and
semantic error-code alignment across `@`-pattern bindings (E0382, E0499), static/HRTB/region
outlives (E0521, E0621, E0623), deref/reassignment/inline-const/dropck borrows (E0499, E0505,
E0597), GAT/edition-2015/const-array/recursive-impl/inference/coercion diagnostics (E0106, E0191,
E0277, E0282, E0283, E0308, E0637), standalone missing const parameters (E0425), `std::vec`
imports (E0432), empty-crate missing `main` with attribute errors (E0601), non-generic
recursive RPIT defining uses (E0792), and post-recovery semantic diagnostics across macro-expanded
statements/expressions, tuple-variant arity (E0023), builtin `PathPat` generics (E0109),
unit-iterator `Vec::collect` (E0277), unconstrained closures/`let x @ ..` (E0282), scalar/range
comparisons (E0308), `std`/`core` module values (E0423), edition-2018+ `use ::local` (E0432),
non-unit `Self` patterns (E0533), macro-in-struct-literal/pattern (E0574), qualified slice/tuple/array
associated patterns (E0599), and malformed expression `#[cfg]`/`#[cfg_attr]` (E0539). `unknown_lints`:
lint names in lint-level attributes of the crate, items and inline modules that rustc does not
know (the list is generated from `rustc -W help` by `scripts/gen-lint-names.sh`); a scoped lint
whose tool is not `clippy`, `rustdoc` or `rustc` is E0710 at any level.

## Feature gates

Unstable features used without `#![feature]` (E0658): internal and experimental attributes
(including `#[lang = ...]`, `#![crate_type = "sdylib"]`, `#[track_caller]` on closure arguments,
and gated attributes inside expanded `macro_rules!` items),
unstable cfg predicates (also the compact `cfg(target(..))` and on the items or crate they strip)
and ABIs (also the perma-unstable `"llvm-intrinsic"`), `const` C-variadic functions, `?` in
`const` functions/items/blocks, `use` of trait associated items (`use Tr::f;`, `use Tr::*;`),
qualified paths in struct literals and struct/tuple-struct patterns (`<T as Tr>::A { .. }`),
`offset_of!` on enums, `$x:guard` macro fragment specifiers, auto traits, trait aliases, extern types,
inherent associated types, `impl Trait` in type aliases, generic consts, const trait impls,
`macro` items, specialization's `default` items and impls, extern fns linked to LLVM intrinsics,
`#[repr(simd)]`, `try` blocks, `yield`, box patterns, negative impls, associated type defaults,
transparent unions, `#[used(linker)]`, `#[link(.., cfg(..))]`, gated `#[doc(..)]` items
(`cfg`, `notable_trait`, `masked`, internal ones), raw pointer `self` types and user types
wrapping `Self` as the type of `self` (`self: Ptr<Self>`), `#[may_dangle]`, unnamed enum
variants (`_ = 1`), `X..` in slice patterns, inner macro attributes (`#![derive(..)]` in a
module), meta-variable expressions (`${count($x)}`, `$$`) in `macro_rules!`, and, even inside
`#[cfg(false)]` code as rustc does, coroutine syntax (`static ||`), `do yeet`, `super let`,
postfix `.match`, `final` trait functions, `const { }` items, `reuse` delegation, pinned
references (`&pin mut T`, `&pin const self`, `ref pin mut x`), named `Fn(msg: T)` parameters,
guard patterns (`(x if c)`), `unsafe<>` binder types, `move(expr)`, `try bikeshed T { }`,
associated const equality (`bar::<Item = 42>()`), and `async` trait bounds (including in
macro-matched fragments),
plus unstable std items (`std::intrinsics`, `mem::TransmuteFrom`, `std::ops::FnPtr`,
`core::io`, `std::gca!`, `core::test_binder_constraints!`, ...), derives (`#[derive(From)]`, `CoercePointee`), attributes (`#[bench]`,
`#[test_case]`), macros (`trace_macros!`, also `log_syntax!` in the arguments of a std macro)
and calling closures, fns and Fn-bounded type parameters by `Fn::call` or `.call(..)` (a crate
that enables any feature is not judged). Default field values (`x: u8 = 3`) are gated even in
`#[cfg(false)]` code; `#[derive]` on items other than structs, enums and unions is E0774, and
`#[test]` on anything but a function is rejected.

## Macros

Macro `#![recursion_limit]` (including eager `concat!` recursion) and empty-matching repetitions.
Format strings and built-in macros: arguments that no placeholder, width or precision refers to
(`println!("Hello", "World")`: "argument never used", also for named arguments and several at
once), missing format string in `write!`, non-string/suffixed format literals, closing-brace fill
chars, and `env!`/`option_env!` arity and string-literal validation. `macro_rules!` matchers and
transcribers: empty `macro_rules!`, missing or unknown fragment specifiers (`$x:t_ty`), duplicate
matcher bindings, malformed repetition operators, `$[...]` transcriber syntax, disallowed fragment
placements (`#[$e]`, `<T as $tr>::Item`, generic args on `#[$p]`), and fragments followed by a token
or fragment outside their FOLLOW set (`$e:expr +`, `$t:ty <`, `$a:expr $($b:tt)*`, `$p:pat |`
in edition 2021), counting a repetition's separator and what follows it. Invocations of such
a macro are not expanded. Item-macro error recovery in standalone crates preserves local
`macro_rules!`, `compile_error!`, and `include!` expansion errors so subsequent semantic checks
(E0130, E0308, E0392, E0425, E0432, E0433, E0561, E0642, E0658, E0747) still run.
