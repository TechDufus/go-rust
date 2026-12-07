<p align="center">
  <img src="docs/assets/banner.svg" alt="gorust: Rust, interpreted in pure Go" width="100%">
</p>

<p align="center">
  <a href="https://github.com/TechDufus/go-rust/actions/workflows/ci.yml"><img src="https://github.com/TechDufus/go-rust/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/TechDufus/go-rust/releases"><img src="https://img.shields.io/github/v/release/TechDufus/go-rust?include_prereleases&sort=semver" alt="Release"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/TechDufus/go-rust" alt="Go version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/TechDufus/go-rust" alt="License: MIT"></a>
</p>

**gorust** runs Rust programs without a Rust toolchain. It parses Rust source, checks it the way
`rustc` does, and executes it on a tree-walking interpreter written in Go with only the standard
library. Programs print what a `rustc` debug build on `x86_64-unknown-linux-gnu` would print, and
exit with the same status, panics included.

<p align="center">
  <img src="docs/assets/demo.svg" alt="gorust run and gorust check in a terminal" width="820">
</p>

## Install

```sh
go install github.com/TechDufus/go-rust/cmd/gorust@latest
```

Prebuilt binaries for Linux, macOS and Windows are attached to each
[release](https://github.com/TechDufus/go-rust/releases). To build from source:

```sh
git clone https://github.com/TechDufus/go-rust && cd go-rust
go build -o bin/gorust ./cmd/gorust
```

## Usage

```sh
gorust run main.rs [args...]       # check, then run: stdout, stderr and exit code as rustc's binary
gorust check main.rs               # compile errors only, with rustc's error codes and positions
gorust check --crate-type lib lib.rs # check a library crate (no `main` required)
gorust parse main.rs               # syntax check only
gorust run --edition 2018 main.rs  # 2015, 2018, 2021 (default) or 2024
gorust version
```

Try the [examples](examples/): `gorust run examples/shapes.rs`.

## How it works

<p align="center">
  <img src="docs/assets/pipeline.svg" alt="Pipeline: syntax, load, check, interp" width="100%">
</p>

| Stage | Package | What it does |
|---|---|---|
| Syntax | [`syntax/`](syntax/) | The full Rust lexical grammar and parser: items, expressions, patterns, types, attributes, `#[cfg]`. |
| Load | [`interp/`](interp/) | `macro_rules!` expansion with hygiene, modules and `use`, impl registration, the std prelude. |
| Check | [`interp/check.go`](interp/check.go) and friends | Type inference, trait bounds, borrows and lifetimes, reported with rustc's error codes. See [docs/CHECKS.md](docs/CHECKS.md). |
| Run | [`interp/`](interp/) | A tree-walking evaluator with rustc's semantics: overflow panics, drop order, memory layout, `catch_unwind`. |

The standard library is part Rust ([`interp/prelude.rs`](interp/prelude.rs)) and part Go natives
(`interp/std_*.go`).

## Parity with rustc

<p align="center">
  <img src="docs/assets/parity.svg" alt="Parity with rustc" width="820">
</p>

Every number comes from running rustc's own `tests/ui` programs and the local crates.io cache
through gorust and comparing with rustc. The checks never reject a program rustc accepts; the
compile-fail rate is the part still growing.

**What works:** modules and visibility; structs, enums and unions; traits with generics,
associated types, GATs, blanket impls and trait objects; closures; pattern matching;
`macro_rules!`; operator overloading; `Deref`/`Index`; threads, channels and atomics;
`Vec`, `HashMap`, `BTreeMap` and the other collections, iterators, formatting, `Box`/`Rc`/`Arc`,
`Cell`/`RefCell`, raw pointers and `transmute`.

**Not yet:** a complete type inference engine, trait solver and borrow checker, so about half of
the programs rustc rejects still run. Also out of scope today: inline assembly, linking foreign C
libraries and proc-macros. Programs that print addresses or `HashMap` iteration order can't match
rustc byte for byte, and a tree-walking interpreter is far slower than compiled Rust.

## Development

```sh
go test ./...                                                  # unit tests and testdata programs
GORUST_PARSE_CORPUS=~/.cargo/registry/src go test ./syntax     # parse every crates.io file you have
go run ./cmd/paritycheck -dir <corpus> -j 16 -list fails.txt   # run a corpus against rustc's results
go run ./cmd/paritycheck -check reject -dir <corpus> -j 16     # compile-fail tests gorust rejects
```

Each program under [`testdata/`](testdata/) carries the output recorded from rustc
(`scripts/gen-expected.sh`); each file under `testdata/check_fail/` carries rustc's errors by
line, column and code (`scripts/gen-check-expected.sh`), which `gorust check` must match exactly,
and includes valid look-alikes that must stay accepted. A corpus test that needs other files
(`mod` files, `include!`) is a directory holding `main.rs`. Run-pass tests whose recorded output
can't be a target (it differs between two rustc runs, or rustc itself miscompiles the program)
are listed with the reason in `scripts/runpass-exclude.txt` and skipped when running.

## Roadmap

- [x] Full Rust grammar (all 15,000 crates.io files parse)
- [x] Interpreter and std for real programs (99.95% of rustc's run-pass tests)
- [x] Compile-time checks with zero false rejections
- [ ] Type inference before running, for programs whose meaning depends on it
- [ ] A complete trait solver and borrow checker
- [ ] Faster execution

## License

[MIT](LICENSE)
