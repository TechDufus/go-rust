# go-rust

A Rust implementation written in Go, using only the Go standard library.
`gorust` parses Rust source and runs it on a tree-walking interpreter. The
interpreter emulates `rustc`'s observable behaviour for a debug build on
`x86_64-unknown-linux-gnu`.

## Usage

```sh
go build -o bin/gorust ./cmd/gorust
bin/gorust run program.rs [args...]   # exit status and stdout/stderr as rustc's binary would produce
bin/gorust run --edition 2015 program.rs
bin/gorust check program.rs           # compile-time errors only, without running
bin/gorust parse program.rs           # syntax check only
```

The edition defaults to 2021. Edition 2015 and 2018 behaviour is modelled (`async`, `await`
and `try` as identifiers, crate-root `use` paths, unformatted single-argument `panic!`);
2024 is accepted and currently behaves like 2021.

`GORUST_CPUPROFILE=file` writes a Go CPU profile of a run.

## What is implemented

- **Syntax** (`syntax/`): the full Rust lexical grammar (raw strings and identifiers, C strings,
  doc comments as attributes), items, expressions, patterns, types and attributes.
  `#[cfg]`/`#[cfg_attr]` are evaluated at parse time.
- **Language** (`interp/`):
  - modules, `use`, visibility (fields, methods and private impls);
  - structs, enums, unions;
  - traits with default methods, supertraits, associated types and consts, GATs, generics
    (resolved per call, including const generics), blanket impls with where-clauses, trait
    objects and upcasting;
  - closures (capture, `move`, Fn traits), pattern matching (binding modes, or-patterns with
    guard backtracking, slices), labeled loops;
  - `macro_rules!` (fragments, repetitions, hygiene, `$crate`) and the builtin macros;
  - operator overloading and `Deref`/`DerefMut`/`Index` with rustc's mutability rules;
  - debug-mode overflow panics, panics with exit code 101, `catch_unwind`;
  - `#[track_caller]` and `Location`;
  - drop order including temporaries and partial moves;
  - memory layout (`size_of`, `align_of`, niches, `repr`), `transmute`, raw pointers, unions,
    C-variadic functions.
- **Standard library**:
  - primitives, `String`/`&str`/`char`, formatting (`{:?}`, `{:#?}`, width, precision, radix);
  - `Vec`, slices, iterators and adapters, `HashMap`/`HashSet`/`BTreeMap`/`BTreeSet`/
    `VecDeque`/`BinaryHeap`;
  - `Option`/`Result`, `Box`/`Rc`/`Arc`/`Weak`, `Cell`/`RefCell`/`OnceCell`;
  - threads, `Mutex`/`RwLock`/`Condvar`, atomics, channels;
  - `std::io` (stdin, stdout, `BufRead`, `Cursor`), `env`, `process`, `time`, `mem`, `ptr`,
    `alloc::Layout`, `num::NonZero`, `task` (`Poll`, `Waker`, `Context`) with futures that
    complete synchronously.

  Parts of std written in Rust live in `interp/prelude.rs`; the rest are Go natives
  (`interp/std_*.go`).
- **Compile-time checks** (`interp/check.go`, `typeck.go`, `borrowck.go`, `sized.go`,
  `bounds.go`, `generics_check.go`, `privacy.go`, `coherence.go`): before running, gorust
  rejects programs with errors rustc reports, using
  rustc's error codes. The checks are lenient: an error is reported only when the checker
  can see it is certain. Missing methods on std receivers count as certain only for names
  that Rust's std does not have (`interp/std_method_names.go`, generated from the toolchain's
  rustdoc by `scripts/gen-std-methods.sh`); a real std method gorust lacks fails only if it
  runs. Like rustc, `gorust check` recovers from syntax errors in items and block statements
  and lexes past unknown characters (reading Unicode lookalikes of ASCII punctuation as
  ASCII): it reports them (with rustc's code for unterminated literals and comments) and checks
  the rest of the file. None of the checks rejects a program of the accept corpora below, but
  they catch only part of what rustc rejects:
  - names: unresolved values (including a local named in a module-level `macro_rules!` body,
    which sees only its own expansion's locals), types, traits, modules and imports (E0425, E0405,
    E0433, E0432, E0422), including a missing middle segment of a path into a crate module
    (`m::missing::f`), a variant followed by more segments, and attribute paths whose head
    is not a tool (`#[stable::skip]`), types used as values (E0423), private items (E0603),
    generic parameters of an enclosing item used in a nested one (E0401), traits written as
    types without `dyn` since edition 2021 (E0782), private fields read outside their module
    (E0616), fields named on raw pointers, `str`, arrays and slices (E0609, or E0615 for a std
    method name), `break`/`continue` outside a loop or inside a closure (E0268, E0267),
    tuple struct constructors with private fields used outside their module (E0603, E0423, E0532),
    names that two glob imports provide with different items of the crate, used in a path,
    pattern, struct literal or import (E0659), associated types named through a concrete
    type without a trait (`S::Ty`, `<S>::Ty`, `Self::Ty` in an inherent impl,
    `f32::consts::PI`: E0223);
  - items: generic arguments in the wrong order (`G<u8, 'a>`: E0747), `'_` and `&` without a
    lifetime in bounds and where clauses (E0637), methods two traits in scope provide for a
    primitive (E0034), generic arguments where none are allowed (on a module, builtin type, type parameter,
    `Self` or a local variable: E0109), associated item constraints on a type that is not a
    trait (`Vec<u8, Item = u8>`: E0229), `impl Trait` outside function signatures (in fields,
    consts, statics, `fn` pointers, `Fn` bounds, closure parameters, casts, paths and `let`
    types: E0562), generic and lifetime argument counts (E0107) of user items and of common std types
    and traits (as std declares them, allocator parameters included), missing lifetime specifiers (E0106), missing
    trait items (E0046), impl items the trait lacks or declares as another kind (E0407,
    E0437, E0438, E0323-E0325), impl methods whose `self`, parameter count, type parameter
    count, receiver mutability, safety (`unsafe fn`), or concrete parameter and return types
    differ from the trait's (E0185, E0186, E0050, E0049, E0053), unconstrained impl type
    parameters (E0207),
    conflicting impls (E0119, including bounded and blanket impls whose bounds may both
    hold), names defined twice in one scope's namespace
    or enum (E0428), imported twice into it (E0252) or both imported and declared (E0255),
    generic parameters (E0403), fields (E0124) and impl items (E0592, E0201) declared twice,
    a name bound twice in one pattern (E0416) or parameter list (E0415), or-pattern
    alternatives not binding the same names (E0408), type and lifetime parameters a struct, enum or union never uses (E0392), trait objects of traits that are not dyn compatible (E0038) or that leave
    associated types unspecified (E0191), calls of functions not declared `const` in constants, statics, const blocks and
    `const fn` bodies (E0015), constants, statics, enum discriminants and array lengths whose
    evaluation panics (E0080), derives over fields that lack the trait (E0277, E0369, E0204);
  - types: unification-based inference over function bodies (std methods typed from
    `interp/std_sigs.rs`, iterators as one `Iter<Item>` type with their producers and common
    adapters, ranges iterated or called on as iterators over their start's type), with
    mismatches in annotations, arguments, returns, operators,
    conditions and patterns, array lengths that are not `usize`, enum discriminants of another type than the
    repr, arguments fixed by a turbofish or by the only impl of a bound trait (`T: Convert<U>`), or by an earlier
    argument of the same type parameter, distinct closure types, and closures that capture
    locals where a fn pointer is expected, `&` patterns on values that are not references,
    range pattern endpoints of another type, and an `if` without `else` whose block has a
    value (E0317 or E0308 by position, as rustc decides)
    (E0308, E0317, E0369, E0277 for operators), `sum`/`product` into a number from items that
    are not that number or a reference to it (E0277), operators on user types without the trait
    (E0369), missing methods and associated items, methods whose explicit self type
    (`self: Box<Self>`, `self: &&A`) the receiver cannot reach, trait methods whose trait is not in scope,
    methods none of a type parameter's crate-trait bounds provide, and derived or inherent
    methods whose derive or impl bounds the receiver's type arguments break, `cloned`/`copied` on an
    `Option`/`Result` of a non-reference, and methods no integer type has on an untyped integer
    (E0599), unsized values (including by-value `?Sized` type parameters, `?Sized` explicit
    arguments to Sized parameters, locals bound to `*x` of `str`, `[T]` or `dyn`, `*x` passed as
    a call argument or struct field value (also of a struct whose last field is unsized),
    `?Sized` parameters and a trait's `Self` given to ADT parameters that need Sized, unsized
    trait arguments and self types in impls of user traits, and unsized `extern` statics), unsatisfied trait bounds (E0277) of generic calls and inherent
    method calls (type parameters judged by their declared bounds, untyped literals by every type
    they may become, references by impls written for references, `Option`/`Result`/tuples/arrays
    by their contents), of user types' parameters where the types
    are used, of impls' supertraits and associated types, of `<T as Trait>::X` projections, of
    concrete parameter defaults (`T: Copy = String`), associated type bindings (`T: Tr<Out = u32>`) the selected impl
    contradicts (E0271)
    and of `[x; n]` repeats needing `Copy`, `for` over non-iterables (scalars, strings, `&&Vec`,
    user types without the traits, ranges without a start), `.await` on `()` or a shared
    reference, arithmetic with a `()` operand (E0277), argument counts (E0061), missing
    match arms (E0004, by pattern-matrix usefulness) and refutable bindings (E0005), patterns
    naming an item of the wrong kind (`C(_)` on a constant, `E::B` on a tuple variant, a struct
    variant as a tuple: E0532, E0164, E0533) or a plain binding named like a static, tuple
    struct or tuple variant (E0530), `as` casts rustc rejects (E0605, E0606,
    E0604, E0054), calls of values that are not functions (E0618), and
    values whose type nothing can fix, such as an unused `let v = Vec::new();`, `let x = [];`,
    `let x = vec![];`, a never-assigned `let x;` or a bare `[];`, also behind `&`, in a tuple
    pattern, an annotation with `_` (`let x: Vec<_> = Vec::new();`) or a `for` loop
    (E0282, or E0283 when the
    type parameter has a trait bound);
  - threads: `Send`/`Sync` bounds of generic calls, shared statics and `trait Foo: Send`
    impls, and closures passed to `thread::spawn` or a `Send` bound that capture such a
    value, given a type that certainly lacks them (`Rc`, raw pointers, `Cell` and `RefCell`
    for `Sync`, structurally through fields and containers) (E0277);
  - regions: a reference returned, pushed into `&mut Vec<&'r T>` or assigned through
    `&mut` from a parameter whose lifetime does not outlive the target's (E0621 and
    rustc's "lifetime may not live long enough");
  - closures bound to a local and passed where `Fn` or `FnMut` is required although their
    body makes them only `FnMut` (writing a capture) or `FnOnce` (moving one out) (E0525);
  - closures that outlive the function but borrow its locals (E0373): a non-`move` closure,
    returned (directly or boxed) or passed to `thread::spawn` or a `'static`-bounded parameter,
    that certainly captures a local by reference (reported only in bodies that type-check);
  - ownership: use after move (E0382), including receivers of methods taking `self`
    (user, bound-trait and listed std methods), closures that write their captures (not `Copy`),
    values moved in a branch or in a previous
    loop iteration, moving out of a borrow (E0507), moving a field out of a type implementing
    `Drop` (E0509), mutability (E0384, E0596, E0594 including writes and `&mut` borrows through an
    index of a `HashMap` or `BTreeMap`, assignments through `&` references and `*const`
    pointers and to immutable statics, E0596 including `&mut self` methods
    through a `&` reference and calls of `FnMut` closures or parameters through a binding not declared `mut`),
    uninitialized use (E0381), and borrow conflicts within straight-line code (E0499, E0502,
    E0505, E0506, E0515, E0597, also `&local` forced to `&'static` or to a lifetime parameter of the function or impl, including
    through explicit generic arguments (`take::<&'static u32>(&c)`, `S::<&'static u32> { t: &c }`)), following loans through
    references, calls of functions returning references, and borrowing methods, precise per field and through dereferences, with call arguments (including
    arguments that mutably borrow a method's receiver place: two-phase `&mut self` receivers allow
    only shared reads, and `IndexMut` indexes reading the indexed place), raw borrows and moves of non-`Copy` generic values (built-in indexing projects, `Vec` indexing borrows the whole);
    type parameters that must outlive `'static` (`&'static T` in a field or annotation,
    `TypeId::of::<T>()`, a `'static`-bounded call, `Box::new(v)` returned as `Box<dyn Trait>`) (E0310);
    temporaries a later-used binding, assignment or pushed element still borrows through a call
    argument or an autoref'd receiver (`let p = id(&String::new());`, `String::from("x").as_str()`) (E0716);
  - unsafe operations outside unsafe code (E0133), including reads of union fields (field
    expressions other than a plain `=` target or `&raw` operand, and patterns that bind or test a
    union field), reported, as rustc does, only in bodies that type-check;
  - generic parameters in const operations (`[u8; N + 1]`), constants of non-structural
    types in patterns, lifetime parameters declared after type parameters, unknown attributes,
    malformed input of built-in attributes (`repr`, `cfg`, `cfg_attr`, `inline`, `must_use`,
    `deprecated`, `link`, word-only attributes, ...) (E0539, E0565);
  - lints made errors by `#![deny]`/`forbid` (also through `unused` and `warnings`):
    `dead_code` for private items named only at their declaration, `unused_variables`,
    `unreachable_code`, `unreachable_patterns` (arms after a catch-all, repeated
    literal or path patterns), `while_true`, `unsafe_op_in_unsafe_fn`, `unused_parens`, `unused_must_use` (Result, `#[must_use]` types and fns), the
    `nonstandard_style` naming lints and
    `unused_imports` (imports of the crate root named nowhere else, traits excepted);
  - unstable features used without `#![feature]` (E0658): internal and experimental
    attributes, unstable cfg predicates and ABIs, the `!` type outside return types, auto traits,
    trait aliases, extern types, inherent associated types, `impl Trait` in type aliases, generic
    consts, const trait impls, `#[repr(simd)]`, `try` blocks, `yield`, box patterns, and, even
    inside `#[cfg(false)]` code as rustc does, `do yeet`, `super let`, postfix `.match`, `final`
    trait functions, `const { }` items and `reuse` delegation, plus unstable std items
    (`std::intrinsics`, `mem::DropGuard`, ...), attributes (`#[bench]`, `#[test_case]`), macros
    (`trace_macros!`) and calling closures by `Fn::call` (a crate that enables any feature
    is not judged);
  - macro recursion limit and empty-matching repetitions.

## Verification

- `go test ./interp` runs every program under `testdata/` and compares its stdout and exit
  code with output recorded from rustc. `scripts/gen-expected.sh` records that output.
- The parser test runs over a directory of real-world crates:

  ```sh
  GORUST_PARSE_CORPUS=~/.cargo/registry/src go test ./syntax -run TestParseCorpus
  ```

  It parses all 15,000 files of the local crates.io cache.
- `cmd/paritycheck` runs a corpus of programs against rustc's recorded behaviour, passing each
  test's `//@ edition:` header on. On the 2,170 runnable `run-pass` tests of rustc's own
  `tests/ui` suite that need no auxiliary crates or special flags, 2,140 (98.6%) match rustc;
  so do all 47 `run-pass` tests that additionally check run results or need edition 2015/2018,
  and all 12 `run-fail` tests.
- `paritycheck -check accept` runs `gorust check` over programs rustc accepts: all 2,170
  run-pass tests pass, and 1,684 of 1,699 `check-pass`/`build-pass` tests. Ten of the other 15
  need companion files the corpus copy lacks (out-of-line modules, `include!` targets); the
  rest need NFC normalization of non-ASCII identifiers, `offset_of!` on a temporary's type,
  or a parser edge case. `-check reject` runs it over rustc's 7,180 compile-fail tests,
  counting a rejection only when it carries one of rustc's error codes: 3,440 (47.9%).

  ```sh
  go run ./cmd/paritycheck -dir <corpus> -j 16 -list fails.txt
  ```

## Known gaps

- **Partial static semantics.** There is no full type inference, trait solver or borrow
  checker: types are inferred at run time from values, expected types and bounds, so a few
  programs whose meaning depends on purely static inference still differ (a literal typed only
  by a later use, evaluation order chosen by the static type of a generic place), and most
  programs rustc rejects for type, trait-bound, lifetime or borrow errors still run.
- **Programs that print memory addresses, `argv[0]` or `HashMap` iteration order** cannot
  produce rustc's byte-identical output.
- **Not available:** inline assembly, linking against foreign C libraries, and proc-macros.
  Only `extern` functions defined in the program itself (or a few libc basics) can be called.
- **Speed.** A tree-walking interpreter is orders of magnitude slower than compiled Rust.
