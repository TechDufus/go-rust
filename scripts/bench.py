#!/usr/bin/env python3
"""Reproducible benchmark suite comparing gorust against rustc.

Measures:
  1. Static check latency: `gorust check` vs `rustc --emit=metadata`
  2. Cold edit-compile-run turnaround: `gorust run` vs `rustc && ./bin` and `rustc -O && ./bin`
     (plus already-compiled native binary execution time)
  3. Compute crossover curve: recursive fib(15..28) showing exact break-even point
  4. Peak RSS memory and toolchain disk footprint
  5. Optional batch check throughput (`--batch-dir ~/.cache/gorust/uicorpus --batch-n 50`)

Usage:
  go build -trimpath -o bin/gorust ./cmd/gorust
  python3 scripts/bench.py
"""

import argparse
import glob
import os
import shutil
import statistics
import subprocess
import tempfile
import time


def run_cmd(cmd):
    subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def bench_ms(fn, warmup=2, iters=15):
    for _ in range(warmup):
        fn()
    times = []
    for _ in range(iters):
        t0 = time.perf_counter()
        fn()
        times.append((time.perf_counter() - t0) * 1000.0)
    return statistics.median(times)


def peak_rss_mb(cmd):
    p = subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    _, _, ru = os.wait4(p.pid, 0)
    return ru.ru_maxrss / 1024.0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--bin", default="./bin/gorust", help="path to gorust binary")
    ap.add_argument("--iters", type=int, default=15, help="timed iterations for fast checks")
    ap.add_argument("--run-iters", type=int, default=7, help="timed iterations for compile+run")
    ap.add_argument("--batch-dir", default="", help="optional directory of .rs files for batch check")
    ap.add_argument("--batch-n", type=int, default=50, help="number of files for batch check")
    args = ap.parse_args()

    gorust = os.path.abspath(args.bin)
    if not os.path.exists(gorust):
        raise SystemExit(f"{gorust} not found; run: go build -trimpath -o bin/gorust ./cmd/gorust")

    rustc_ver = subprocess.check_output(["rustc", "--version"], text=True).strip()
    go_ver = subprocess.check_output(["go", "version"], text=True).strip()
    print(f"Benchmarking {gorust}")
    print(f"  rustc: {rustc_ver}")
    print(f"  go:    {go_ver}\n")

    tmp = tempfile.mkdtemp(prefix="gorust_bench_")
    try:
        meta_out = os.path.join(tmp, "out.rmeta")
        bin_out = os.path.join(tmp, "prog")

        hello_rs = os.path.join(tmp, "hello.rs")
        with open(hello_rs, "w") as f:
            f.write('fn main() { println!("hello, world!"); }\n')

        def write_fib(n):
            p = os.path.join(tmp, f"fib_{n}.rs")
            with open(p, "w") as f:
                f.write(
                    f"fn fib(n: u64) -> u64 {{\n"
                    f"    if n <= 1 {{ return n; }}\n"
                    f"    fib(n - 1) + fib(n - 2)\n"
                    f"}}\n"
                    f'fn main() {{ println!("{{}}", fib({n})); }}\n'
                )
            return p

        print("=== 1. Static check (gorust check vs rustc --emit=metadata) ===")
        check_cases = [
            ("examples/borrow_error.rs (6L, fail)", "examples/borrow_error.rs"),
            ("examples/shapes.rs (44L, pass)", "examples/shapes.rs"),
            ("testdata/std_str/str_algos.rs (221L, pass)", "testdata/std_str/str_algos.rs"),
            ("testdata/check_fail/borrow_conflicts_extra.rs (425L, fail)", "testdata/check_fail/borrow_conflicts_extra.rs"),
        ]
        for label, path in check_cases:
            g = bench_ms(lambda p=path: run_cmd([gorust, "check", "--edition", "2021", p]), iters=args.iters)
            r = bench_ms(lambda p=path: run_cmd(["rustc", "--edition", "2021", "--emit=metadata", "-o", meta_out, p]), iters=args.iters)
            print(f"  {label:60s} | gorust: {g:6.2f} ms | rustc: {r:6.2f} ms | {r/g:5.1f}x")

        print("\n=== 2. Cold edit-compile-run (gorust run vs rustc + ./bin) ===")
        run_cases = [
            ("hello.rs (1L)", hello_rs),
            ("examples/shapes.rs (44L)", "examples/shapes.rs"),
            ("testdata/drop/let_else_drop_order.rs (270L)", "testdata/drop/let_else_drop_order.rs"),
            ("testdata/std_str/str_algos.rs (221L)", "testdata/std_str/str_algos.rs"),
        ]
        for label, path in run_cases:
            g = bench_ms(lambda p=path: run_cmd([gorust, "run", "--edition", "2021", p]), warmup=2, iters=args.run_iters)
            rd = bench_ms(
                lambda p=path: (run_cmd(["rustc", "--edition", "2021", "-o", bin_out, p]), run_cmd([bin_out])),
                warmup=1,
                iters=args.run_iters,
            )
            ro = bench_ms(
                lambda p=path: (run_cmd(["rustc", "--edition", "2021", "-O", "-o", bin_out, p]), run_cmd([bin_out])),
                warmup=1,
                iters=args.run_iters,
            )
            run_cmd(["rustc", "--edition", "2021", "-O", "-o", bin_out, path])
            rw = bench_ms(lambda: run_cmd([bin_out]), warmup=2, iters=args.iters)
            print(
                f"  {label:44s} | gorust: {g:6.2f} ms | rustc(dbg)+run: {rd:6.2f} ms ({rd/g:4.1f}x) "
                f"| rustc(-O)+run: {ro:6.2f} ms ({ro/g:4.1f}x) | prebuilt -O: {rw:4.2f} ms"
            )

        print("\n=== 3. Compute crossover (recursive fib) ===")
        for n in [15, 20, 25, 26, 27, 28]:
            p = write_fib(n)
            g = bench_ms(lambda p=p: run_cmd([gorust, "run", p]), warmup=1, iters=5)
            rd = bench_ms(
                lambda p=p: (run_cmd(["rustc", "--edition", "2021", "-o", bin_out, p]), run_cmd([bin_out])),
                warmup=1,
                iters=5,
            )
            run_cmd(["rustc", "--edition", "2021", "-O", "-o", bin_out, p])
            rw = bench_ms(lambda: run_cmd([bin_out]), warmup=2, iters=10)
            print(f"  fib({n:2d}) | gorust run: {g:6.1f} ms | rustc(dbg)+run: {rd:6.1f} ms ({rd/g:4.2f}x) | prebuilt -O: {rw:4.2f} ms")

        print("\n=== 4. Peak RSS & footprint (examples/shapes.rs) ===")
        for label, cmd in [
            ("gorust check", [gorust, "check", "examples/shapes.rs"]),
            ("gorust run", [gorust, "run", "examples/shapes.rs"]),
            ("rustc --emit=metadata", ["rustc", "--edition", "2021", "--emit=metadata", "-o", meta_out, "examples/shapes.rs"]),
            ("rustc (debug)", ["rustc", "--edition", "2021", "-o", bin_out, "examples/shapes.rs"]),
            ("rustc -O (release)", ["rustc", "--edition", "2021", "-O", "-o", bin_out, "examples/shapes.rs"]),
        ]:
            print(f"  Peak RSS | {label:25s} | {peak_rss_mb(cmd):6.1f} MB")
        bin_mb = os.path.getsize(gorust) / (1024 * 1024)
        sysroot = subprocess.check_output(["rustc", "--print", "sysroot"], text=True).strip()
        du_out = subprocess.check_output(["du", "-sh", sysroot], text=True).split()[0]
        print(f"  Footprint| gorust binary: {bin_mb:.1f} MB | rustc sysroot: {du_out}")

        if args.batch_dir:
            files = sorted([f for f in glob.glob(os.path.join(os.path.expanduser(args.batch_dir), "*.rs")) if os.path.isfile(f)])[: args.batch_n]
            if files:
                print(f"\n=== 5. Batch check ({len(files)} files sequential) ===")
                t0 = time.perf_counter()
                for f in files:
                    run_cmd([gorust, "check", "--edition", "2021", f])
                gt = time.perf_counter() - t0
                t0 = time.perf_counter()
                for f in files:
                    run_cmd(["rustc", "--edition", "2021", "--emit=metadata", "-o", meta_out, f])
                rt = time.perf_counter() - t0
                print(f"  gorust check: {gt:.2f} s ({gt/len(files)*1000:.1f} ms/file) | rustc: {rt:.2f} s ({rt/len(files)*1000:.1f} ms/file) | {rt/gt:.1f}x")
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
