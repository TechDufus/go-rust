package cgen_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cgen "github.com/TechDufus/go-rust/codegen/c"
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func buildAndRun(t *testing.T, name, src string, optimize bool, args ...string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	rsPath := filepath.Join(dir, name+".rs")
	binPath := filepath.Join(dir, name)
	if err := os.WriteFile(rsPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var buildOut, buildErr bytes.Buffer
	code := cgen.Build(rsPath, src, cgen.BuildOptions{
		Edition:  syntax.Edition2021,
		Optimize: optimize,
		Output:   binPath,
	}, &buildOut, &buildErr)
	if code != 0 {
		t.Fatalf("gorust build failed (code %d):\nstdout: %s\nstderr: %s", code, buildOut.String(), buildErr.String())
	}
	cmd := exec.Command(binPath, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("running built binary failed: %v", err)
		}
	}
	return out.String(), exitCode
}

func assertMatchesInterp(t *testing.T, name, src string, optimize bool) {
	t.Helper()
	nativeOut, nativeCode := buildAndRun(t, name, src, optimize)
	var interpOut, interpErr bytes.Buffer
	interpCode := interp.RunWithCfg(name+".rs", src, syntax.Edition2021, nil, nil, strings.NewReader(""), &interpOut, &interpErr)
	if nativeCode != interpCode {
		t.Fatalf("%s: exit code mismatch: native=%d interp=%d\nnative out: %q\ninterp out: %q\ninterp err: %q",
			name, nativeCode, interpCode, nativeOut, interpOut.String(), interpErr.String())
	}
	if nativeOut != interpOut.String() {
		t.Fatalf("%s: stdout mismatch:\nnative:\n%s\ninterp:\n%s", name, nativeOut, interpOut.String())
	}
}

func TestBuildHello(t *testing.T) {
	src := `fn main() { println!("hello from native gorust!"); }`
	assertMatchesInterp(t, "hello_dbg", src, false)
	assertMatchesInterp(t, "hello_opt", src, true)
}

func TestBuildExamplesShapes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "shapes.rs"))
	if err != nil {
		t.Fatal(err)
	}
	assertMatchesInterp(t, "shapes_dbg", string(data), false)
	assertMatchesInterp(t, "shapes_opt", string(data), true)
}

func TestBuildGenericsEnumsControlFlow(t *testing.T) {
	src := `
#[derive(Debug)]
struct Pair<T> {
    a: T,
    b: T,
}

impl<T> Pair<T> {
    fn new(a: T, b: T) -> Self {
        Self { a, b }
    }
}

enum Op {
    Add(i32, i32),
    Mul { x: i32, y: i32 },
    Zero,
}

fn eval(op: &Op) -> i32 {
    match op {
        Op::Add(a, b) => a + b,
        Op::Mul { x, y } => x * y,
        Op::Zero => 0,
    }
}

fn fib(n: u32) -> u64 {
    if n <= 1 {
        return n as u64;
    }
    fib(n - 1) + fib(n - 2)
}

fn main() {
    let p = Pair::new(10i32, 32i32);
    println!("pair: {} {}", p.a, p.b);
    let ops = vec![Op::Add(3, 4), Op::Mul { x: 6, y: 7 }, Op::Zero];
    let mut sum = 0;
    for op in &ops {
        sum += eval(op);
    }
    println!("ops sum={} fib(20)={}", sum, fib(20));

    let v: Vec<i32> = (1..=5).map(|x| x * x).collect();
    let total: i32 = v.iter().sum();
    println!("squares len={} total={}", v.len(), total);

    let mut i = 0;
    let found = loop {
        i += 1;
        if i * i == 49 {
            break i;
        }
    };
    let mut a = 10;
    let mut b = 25;
    (a, b) = (b, a + b);
    println!("loop break={} swap=({},{})", found, a, b);
}
`
	assertMatchesInterp(t, "generics_opt", src, true)
}

func TestBuildExternCFFI(t *testing.T) {
	// Calls real libc/libm functions directly via `extern "C"`!
	src := `
extern "C" {
    fn abs(x: i32) -> i32;
    fn strlen(s: *const u8) -> usize;
    fn floor(x: f64) -> f64;
}

fn main() {
    let a = unsafe { abs(-42) };
    let msg = b"hello ffi\0";
    let n = unsafe { strlen(&msg[0] as *const u8) };
    let f = unsafe { floor(3.9) };
    println!("ffi: abs={} strlen={} floor={:.1}", a, n, f);
}
`
	out, code := buildAndRun(t, "ffi_test", src, true)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (out=%q)", code, out)
	}
	want := "ffi: abs=42 strlen=9 floor=3.0\n"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestEmitMIRAndC(t *testing.T) {
	src := `fn main() { let x = 2 + 3; println!("{}", x); }`
	var mirBuf, cBuf, errBuf bytes.Buffer
	if code := cgen.Build("t.rs", src, cgen.BuildOptions{Emit: "mir"}, &mirBuf, &errBuf); code != 0 {
		t.Fatalf("emit mir failed: %s", errBuf.String())
	}
	if !strings.Contains(mirBuf.String(), "fn gr_fn_main") {
		t.Fatalf("unexpected MIR output:\n%s", mirBuf.String())
	}
	if code := cgen.Build("t.rs", src, cgen.BuildOptions{Emit: "c"}, &cBuf, &errBuf); code != 0 {
		t.Fatalf("emit c failed: %s", errBuf.String())
	}
	if !strings.Contains(cBuf.String(), "int main(int argc, char **argv)") {
		t.Fatalf("unexpected C output:\n%s", cBuf.String())
	}
}

func TestBuildWave1Features(t *testing.T) {
	src := `
use std::cell::{Cell, RefCell};
use std::collections::{HashMap, HashSet};
use std::rc::Rc;

struct Node {
    val: i32,
    grad: Cell<f64>,
    children: Vec<Rc<Node>>,
}

enum Expr {
    Add(i32, i32),
    Sub(i32, i32),
    Lit(i32),
}

fn main() {
    // Nested recursive local fn + const
    const BASE: i32 = 10;
    fn fact(n: i32) -> i32 {
        if n <= 1 { 1 } else { n * fact(n - 1) }
    }
    println!("fact={} base={}", fact(6), BASE);

    // Rc + Cell + HashSet<*const Node>
    let leaf = Rc::new(Node { val: 7, grad: Cell::new(0.0), children: vec![] });
    let root = Rc::new(Node { val: 1, grad: Cell::new(1.0), children: vec![leaf.clone(), leaf.clone()] });
    let mut visited: HashSet<*const Node> = HashSet::new();
    let mut sum = 0;
    fn dfs(n: &Rc<Node>, visited: &mut HashSet<*const Node>, sum: &mut i32) {
        let ptr = Rc::as_ptr(n);
        if visited.insert(ptr) {
            *sum += n.val;
            n.grad.set(n.grad.get() + 2.5);
            for ch in &n.children {
                dfs(ch, visited, sum);
            }
        }
    }
    dfs(&root, &mut visited, &mut sum);
    println!("dag sum={} count={} leaf_grad={:.1}", sum, visited.len(), leaf.grad.get());

    // RefCell
    let rc_vec = Rc::new(RefCell::new(vec![1i32, 2, 3]));
    rc_vec.borrow_mut().push(4);
    println!("refcell len={}", rc_vec.borrow().len());

    // Slice patterns + OrPat with bindings
    let arr = [10, 20, 30, 40];
    let ends = match arr.as_slice() {
        [first, .., last] => first + last,
        _ => 0,
    };
    let e = Expr::Sub(9, 4);
    let pair_sum = match e {
        Expr::Add(a, b) | Expr::Sub(a, b) => a + b,
        Expr::Lit(v) => v,
    };
    println!("ends={} pair_sum={}", ends, pair_sum);

    // Composable iterator pipelines + rev ranges + mem/cmp
    let evens: Vec<i32> = (0..10).rev().filter(|x| x % 2 == 0).map(|x| x * 3).collect();
    let total: i32 = evens.iter().sum();
    let map: HashMap<usize, i32> = evens.iter().copied().enumerate().collect();
    let mut x = 5i32;
    let mut y = 9i32;
    std::mem::swap(&mut x, &mut y);
    let old = std::mem::replace(&mut x, 100);
    println!(
        "evens_len={} total={} map0={} swap=({},{},{}) minmax=({},{})",
        evens.len(), total, map[&0], x, y, old, std::cmp::min(x, y), std::cmp::max(x, y)
    );
}
`
	assertMatchesInterp(t, "wave1_opt", src, true)
}
