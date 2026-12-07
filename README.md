<p align="center">
  <img src="docs/assets/social-preview.png" alt="go-rust: Pure-Go Rust Frontend & Interpreter" width="820">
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
gorust run --edition 2018 --cfg feature="std" main.rs  # editions 2015, 2018, 2021 (default) or 2024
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

Every number comes from running `rustc`'s own `tests/ui` programs and the local crates.io cache
through `gorust` and comparing against `rustc`:

- **Parser:** 15,000 / 15,000 crates.io `.rs` files parse (**100%**).
- **Valid programs:** 3,869 / 3,869 valid `tests/ui` programs are accepted by `gorust check` with zero false rejections (**100%**).
- **Run-pass interpreter:** 2,163 / 2,164 `tests/ui` run-pass tests match `rustc`'s stdout and exit code (**99.95%**; the sole difference is `drop/issue-90752-raw-ptr-shenanigans.rs`, which asserts a known `rustc` MIR drop-elaboration leak bug).
- **Compile-fail checker:** 7,176 / 7,179 `tests/ui` compile-fail tests are rejected with `rustc`'s matching error code (**99.96%**; the only 3 remaining tests are `rustc` internal query-cycle ICE regression tests).
- **Real-world OSS & AI/LLM projects:** 20 / 20 tested zero-dependency OSS crates & CLI tools (`httparse`, `base64`, `unicode-segmentation`, `matchit`, `anstyle`, `lexopt`, `pico-args`, `tinyjson`, `nojson`, `untrusted`, `subtle`, `shlex`, `lisp-rs`, `risp`, etc.) and 3 / 3 zero-dependency Rust AI/LLM engines (`llama2.rs`, `microgpt-rust`, `Oxidized-GPT`) run end-to-end and match `rustc 1.100.1` byte-for-byte.

**What works:** modules and visibility; structs, enums and unions; traits with generics,
associated types, GATs, blanket impls and trait objects; closures; pattern matching;
`macro_rules!`; operator overloading; `Deref`/`Index`; threads, channels and atomics;
`Vec`, `HashMap`, `BTreeMap` and the other collections, iterators, formatting, `Box`/`Rc`/`Arc`,
`Cell`/`RefCell`, raw pointers and `transmute`; and static checking across name resolution, type
inference, trait solving, borrows, lifetimes, const evaluation, feature gates, and lints.

**Out of scope / not yet:** inline assembly, linking foreign C libraries, and proc-macros. Programs
that print addresses or `HashMap` iteration order can't match `rustc` byte for byte, and a
tree-walking interpreter is far slower than compiled Rust.

## Benchmarks

<p align="center">
  <img src="docs/assets/benchmarks.svg" alt="gorust vs rustc 1.100.1 benchmarks" width="820">
</p>

Measured on Linux `x86_64` (AMD Ryzen 9 5950X, `rustc 1.100.1`, Go 1.27) via [`scripts/bench.py`](scripts/bench.py).
Because `gorust` skips LLVM codegen and system linking, it wins decisively on **cold edit → run
turnaround**, **static checking**, **memory**, and **install size** — while compiled native `rustc`
binaries win decisively on **CPU-bound execution** once built:

| Workload | `gorust` | `rustc` (debug) | `rustc -O` | Prebuilt `-O` binary |
|---|---:|---:|---:|---:|
| Cold run: `hello.rs` (1L) | **7.2 ms** | 206.5 ms (28.8×) | 207.9 ms (29.0×) | 0.49 ms |
| Cold run: [`examples/shapes.rs`](examples/shapes.rs) (44L) | **24.2 ms** | 238.5 ms (9.8×) | 322.9 ms (13.3×) | 0.51 ms |
| Cold run: `let_else_drop_order.rs` (270L) | **86.3 ms** | 256.1 ms (3.0×) | 358.2 ms (4.2×) | 0.54 ms |
| Cold run: `str_algos.rs` (221L) | **109.3 ms** | 287.4 ms (2.6×) | 502.4 ms (4.6×) | 0.61 ms |
| Check: [`examples/borrow_error.rs`](examples/borrow_error.rs) (6L, fail) | **13.7 ms** | 187.1 ms (13.7×) | — | — |
| Check: 50 `tests/ui` files (sequential) | **0.88 s** (17.6 ms/file) | 9.36 s (10.6×) | — | — |
| Compute crossover: `fib(20)` (~22k calls) | **22.6 ms** | 212.1 ms (9.4×) | — | 0.55 ms |
| Compute crossover: `fib(26)` (~393k calls) | **205.9 ms** | 209.4 ms (1.0×) | — | 0.78 ms |
| Compute crossover: `fib(28)` (~1.03M calls) | 510.9 ms | **210.8 ms** (0.4×) | — | 1.06 ms |
| Peak RSS (`shapes.rs`) | **32.0 MB** (30.2 check) | 154.4 MB (112.3 check) | 155.6 MB | — |
| Toolchain footprint on disk | **19.3 MB** | 1.7 GB (~88×) | 1.7 GB | — |

Reproduce on your own machine:

```sh
go build -trimpath -o bin/gorust ./cmd/gorust
python3 scripts/bench.py
```

### Real-world Rust AI / LLM benchmarks

To stress-test both correctness and pure compute on realistic workloads, we ran three zero-dependency pure-Rust AI/LLM implementations against `rustc 1.100.1`: [`leo-du/llama2.rs`](https://github.com/leo-du/llama2.rs) (unmodified Llama-2 Transformer inference), [`aarambh-darshan/microgpt-rust`](https://github.com/aarambh-darshan/microgpt-rust) (edition 2024 `Rc`/`RefCell` autograd GPT training + inference), and [`hrhrprasath/Oxidized-GPT`](https://github.com/hrhrprasath/Oxidized-GPT) (arena-graph autograd GPT training + inference). Every run matched `rustc`'s output byte-for-byte (exact tokens, loss values, and generated samples):

| AI / LLM Workload | `gorust check` | `rustc` debug compile | `rustc -O` compile | Native debug run | Native `-O` run | `gorust run` (check + run) | Output vs `rustc` |
|---|---:|---:|---:|---:|---:|---:|:---:|
| **`llama2.rs`** (23K params, 16 tok) | 288 ms | 269 ms | 539 ms | 4.87 ms | 1.38 ms | **543 ms** (~100 tok/s) | Exact match |
| **`llama2.rs`** (170K params, 32 tok) | 288 ms | 269 ms | 539 ms | 51.8 ms | 5.45 ms | **3,019 ms** (~11.7 tok/s) | Exact match |
| **`microgpt-rust`** (4K params, train + gen) | 260 ms | 315 ms | 802 ms | 45.0 ms | 14.2 ms | **15,197 ms** | Exact match |
| **`Oxidized-GPT`** (4K params, train + gen) | 362 ms | 293 ms | 611 ms | 8.53 ms | 3.90 ms | **10,562 ms** | Exact match |

On tiny cold inference (`llama2.rs`, 23K params), `gorust run` (543 ms) ties `rustc -O` cold compile + run (540 ms) without producing a binary; on heavier matmuls and scalar autograd loops, native LLVM `-O` code pulls ~185×–2,600× ahead at pure compute.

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

- [x] Full Rust grammar (15,000 / 15,000 crates.io files parse — 100%)
- [x] Interpreter and std for real programs (2,163 / 2,164 run-pass tests — 99.95%)
- [x] Compile-time checks with zero false rejections (3,869 / 3,869 valid programs accepted — 100%)
- [x] Compile-fail diagnostic parity across type inference, trait solving, borrows, and lifetimes (7,176 / 7,179 — 99.96%)
- [ ] Type inference before running, for programs whose runtime meaning depends on it
- [ ] Faster execution

## License

[MIT](LICENSE)
