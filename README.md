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
  `tests/ui` suite that need no auxiliary crates or special flags, 2,122 (97.8%) match rustc;
  so do all 47 `run-pass` tests that additionally check run results or need edition 2015/2018,
  and all 12 `run-fail` tests.

  ```sh
  go run ./cmd/paritycheck -dir <corpus> -j 16 -list fails.txt
  ```

## Known gaps

- **No static type checker.** Types are inferred at run time from values, expected types and
  bounds, so a few programs whose meaning depends on purely static inference still differ.
  Examples are a literal typed only by a later use, and evaluation order chosen by the static
  type of a generic place.
- **Programs that print memory addresses, `argv[0]` or `HashMap` iteration order** cannot
  produce rustc's byte-identical output.
- **Not available:** inline assembly, linking against foreign C libraries, and proc-macros.
  Only `extern` functions defined in the program itself (or a few libc basics) can be called.
- **Speed.** A tree-walking interpreter is orders of magnitude slower than compiled Rust.
