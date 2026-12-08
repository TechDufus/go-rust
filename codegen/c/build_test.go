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

func TestBuildWave2Features(t *testing.T) {
	src := `
use std::ops::{Add, AddAssign, Index};

static ARR: [isize; 3] = [10, 20, 30];
static BYTES: &[u8] = b"rust";

trait Mapper {
    type Output;
    fn map_val(&self) -> Self::Output;
}

#[derive(Clone, Debug, PartialEq)]
struct Vec2 {
    x: i32,
    y: i32,
}

impl Mapper for Vec2 {
    type Output = i32;
    fn map_val(&self) -> Self::Output {
        self.x + self.y
    }
}

impl Add for Vec2 {
    type Output = Vec2;
    fn add(self, rhs: Vec2) -> Vec2 {
        Vec2 { x: self.x + rhs.x, y: self.y + rhs.y }
    }
}

impl AddAssign for Vec2 {
    fn add_assign(&mut self, rhs: Vec2) {
        self.x += rhs.x;
        self.y += rhs.y;
    }
}

impl Index<usize> for Vec2 {
    type Output = i32;
    fn index(&self, idx: usize) -> &i32 {
        if idx == 0 { &self.x } else { &self.y }
    }
}

#[derive(Debug, PartialEq)]
enum Color {
    Red = 10,
    Green = 20,
    Blue = 30,
}

struct Wrap<T: Mapper> {
    item: T,
    mapped: T::Output,
}

struct Pair<A, B>(A, B);

fn apply<T, F: Fn(T) -> T>(x: T, f: F) -> T {
    f(x)
}

fn unbox<T>(b: Box<T>) -> T {
    *b
}

fn main() {
    println!("static arr={:?} bytes_len={}", ARR, BYTES.len());

    let mut v = Vec2 { x: 1, y: 2 } + Vec2 { x: 3, y: 4 };
    v += Vec2 { x: 10, y: 20 };
    println!("vec2={:?} idx=({},{})", v, v[0], v[1]);

    let w = Wrap { item: Vec2 { x: 5, y: 6 }, mapped: 11 };
    let p = Pair(w.mapped, "ok");
    let boxed: Box<_> = Box::new(Vec2 { x: 7, y: 8 });
    let mut b2 = boxed.clone();
    b2.x = 99;
    println!("wrap={} pair=({},{}) box=({},{}) unbox={}", w.mapped, p.0, p.1, boxed.x, b2.x, unbox::<Vec2>(Box::new(Vec2 { x: 42, y: 0 })).x);

    println!("color_disc={} eq={}", Color::Green as isize, [1, 2, 3] == [1, 2, 3]);
    println!("apply={}", apply(21, |n: i32| n * 2));

    let nums = [1, 2, 3, 4];
    let matched = match nums {
        [1, 99, ..] => -1,
        [1, second, ref tail @ ..] => second + tail.len() as i32,
        _ => 0,
    };
    println!("slice_match={} dbg={:?} opt={:?}", matched, vec![1, 2, 3], Some((10, "hi")));
}
`
	assertMatchesInterp(t, "wave2_opt", src, true)
}

func TestBuildWave3Features(t *testing.T) {
	src := `
trait Speak {
    fn speak(&self) -> i32;
}

struct Dog { n: i32 }
struct Cat { n: i32 }

impl Speak for Dog {
    fn speak(&self) -> i32 { self.n * 2 }
}
impl Speak for Cat {
    fn speak(&self) -> i32 { self.n + 10 }
}

fn call_dyn(s: &dyn Speak) -> i32 {
    s.speak()
}

fn call_apit(s: impl Speak) -> i32 {
    s.speak()
}

struct Track(&'static str);
impl Drop for Track {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    // 1. Real dyn Trait fat pointers (&dyn Trait and Box<dyn Trait>) + APIT
    let d = Dog { n: 5 };
    let c = Cat { n: 7 };
    let boxed: Vec<Box<dyn Speak>> = vec![Box::new(Dog { n: 3 }), Box::new(Cat { n: 4 })];
    println!("dyn ref=({},{}) apit={} box=({},{})",
        call_dyn(&d), call_dyn(&c), call_apit(Dog { n: 9 }), boxed[0].speak(), boxed[1].speak());

    // 2. Capturing closures (move, FnMut, and Box<dyn Fn>)
    let factor = 10;
    let mul = move |x: i32| x * factor;
    let mut acc = 0;
    let mut add_to = |v: i32| { acc += v; acc };
    let a1 = add_to(5);
    let a2 = add_to(7);
    let dyn_fn: Box<dyn Fn(i32) -> i32> = Box::new(move |x: i32| x + factor);
    println!("closures mul={} acc=({},{}) dyn_fn={}", mul(4), a1, a2, dyn_fn(32));

    // 3. Drop order (scope exit, explicit drop, reassignment, Vec element drops)
    let _a = Track("a");
    {
        let _b = Track("b");
        println!("inner");
    }
    let c_tr = Track("c");
    drop(c_tr);
    let mut r = Track("r1");
    r = Track("r2");
    println!("r={}", r.0);
}
`
	assertMatchesInterp(t, "wave3_dbg", src, false)
	assertMatchesInterp(t, "wave3_opt", src, true)

	// 4. Debug mode checked integer overflow panics with exit code 101 (matching rustc!)
	ovSrc := `
fn add(a: u8, b: u8) -> u8 { a + b }
fn main() { println!("{}", add(200, 100)); }
`
	_, dbgCode := buildAndRun(t, "wave3_overflow_dbg", ovSrc, false)
	if dbgCode != 101 {
		t.Fatalf("expected debug overflow panic exit 101, got %d", dbgCode)
	}
}

func TestBuildWave4Features(t *testing.T) {
	src := `
use std::cell::Cell;
use std::ops::{Bound, RangeBounds};
use std::rc::Rc;

fn zeros<const N: usize>() -> [i32; N] {
    [7; N]
}

struct Counter {
    cur: i32,
    end: i32,
}

impl Iterator for Counter {
    type Item = i32;
    fn next(&mut self) -> Option<i32> {
        if self.cur < self.end {
            let v = self.cur;
            self.cur += 1;
            Some(v)
        } else {
            None
        }
    }
}

struct Holder<T = i32>(T);

trait Produce {
    type Out;
    fn produce(&self) -> <Self as Produce>::Out;
}

struct Producer(i32);
impl Produce for Producer {
    type Out = i32;
    fn produce(&self) -> i32 { self.0 * 3 }
}

fn call_prod(p: &dyn Produce<Out = i32>) -> i32 {
    p.produce()
}

fn range_desc(r: impl RangeBounds<u32>) -> (i32, i32) {
    let lo = match r.start_bound() {
        Bound::Included(&x) => x as i32,
        Bound::Excluded(&x) => (x + 1) as i32,
        Bound::Unbounded => -1,
    };
    let hi = match r.end_bound() {
        Bound::Included(&x) => x as i32,
        Bound::Excluded(&x) => (x - 1) as i32,
        Bound::Unbounded => -1,
    };
    (lo, hi)
}

fn take_rc_cell(c: Rc<Cell<usize>>) -> usize {
    c.set(c.get() + 5);
    c.get()
}

fn main() {
    // 1. Const generics
    let arr: [i32; 4] = zeros();
    println!("const_gen={:?}", arr);

    // 2. Custom Iterator protocol (for, collect, skip, take, filter, map, sum, count)
    let mut for_sum = 0;
    for x in (Counter { cur: 1, end: 6 }).skip(1).take(3) {
        for_sum += x;
    }
    let evens: Vec<i32> = (Counter { cur: 0, end: 8 }).filter(|x| *x % 2 == 0).map(|x| x * 10).collect();
    let cnt = (Counter { cur: 0, end: 5 }).count();
    let total: i32 = (Counter { cur: 1, end: 5 }).sum();
    println!("iter for={} evens={:?} cnt={} sum={}", for_sum, evens, cnt, total);

    // 3. slice::Iter next / next_back + collect::<Result<Vec<_>, _>>
    let data = [10u8, 20, 30, 40];
    let mut it = data.iter();
    let first = *it.next().unwrap();
    let last = *it.next_back().unwrap();
    let parsed: Result<Vec<i32>, &str> = [1, 2, 3].iter().map(|x| Ok(*x * 2)).collect();
    println!("slice_iter=({},{}) res={:?}", first, last, parsed);

    // 4. RangeBounds on Range, RangeInclusive, RangeFull
    println!("ranges={:?} {:?} {:?}", range_desc(2..10), range_desc(2..=10), range_desc(..));

    // 5. Checked / saturating / overflowing / endian integer ops
    let ov = 250u8.checked_add(10);
    let ok = 200u8.checked_add(10);
    let sat = 5u8.saturating_sub(20);
    let (w, flag) = 200u8.overflowing_add(100);
    let be = u32::from_be_bytes([0x12, 0x34, 0x56, 0x78]);
    println!("ints={:?} {:?} {} ({},{}) {:#x}", ov, ok, sat, w, flag, be);

    // 6. Generic default type param + dyn Trait<Assoc = T> + Box<[T]> + TuplePat with ..
    let h: Holder = Holder(99);
    let p = Producer(14);
    let bs: Box<[i32]> = Box::new([1, 2, 3]);
    let (t0, .., tlast) = (10, 20, 30, 40);
    println!("misc={} {} {} ({},{})", h.0, call_prod(&p), bs.len(), t0, tlast);

    // 7. Forward let-hint inference on Rc<Cell<usize>>
    let state = Rc::new(Cell::new(10));
    println!("cell={}", take_rc_cell(state.clone()));
}
`
	assertMatchesInterp(t, "wave4_dbg", src, false)
	assertMatchesInterp(t, "wave4_opt", src, true)
}
