package cgen_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

// Polymorphic recursion (`walk::<T>` instantiating `walk::<&T>`) is
// rejected at rustc's recursion limit instead of lowering forever.
func TestBuildPolymorphicRecursionLimit(t *testing.T) {
	src := `
fn walk<T: std::fmt::Debug>(x: T, n: u32) -> u32 {
    if n == 0 {
        return 0;
    }
    1 + walk(&x, n - 1)
}
fn main() { println!("{}", walk(1u8, 3)); }
`
	var out, errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- cgen.Build("t.rs", src, cgen.BuildOptions{Emit: "mir"}, &out, &errBuf) }()
	select {
	case code := <-done:
		if code == 0 || !strings.Contains(errBuf.String(), "reached the recursion limit while instantiating `walk`") {
			t.Fatalf("code %d, stderr %q", code, errBuf.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("lowering did not stop at the recursion limit")
	}
}

// Two modules each declare `trait double` and implement it for the same
// type: the methods need distinct C names, and each call resolves to the
// trait in scope (native only: the interpreter's method lookup does not
// filter traits by scope yet).
func TestBuildSameNameTraitsAcrossModules(t *testing.T) {
	src := `mod a {
    pub trait double { fn double(self) -> usize; }
    impl double for Box<usize> { fn double(self) -> usize { *self * 2 } }
    pub fn run() -> usize { let x: Box<_> = Box::new(3); x.double() }
}
mod b {
    pub trait double { fn double(self: Box<Self>) -> usize; }
    impl double for Box<usize> { fn double(self: Box<Box<usize>>) -> usize { **self * 10 } }
    pub fn run() -> usize { let x: Box<Box<_>> = Box::new(Box::new(4)); x.double() }
}
fn main() { println!("{} {}", a::run(), b::run()); }
`
	out, code := buildAndRun(t, "same_name_traits", src, false)
	if want := "6 40\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `slice::from_raw_parts_mut(p.cast(), n)` returned as `&mut [MaybeUninit<Tag>]`
// (hashbrown's ctrl_slice): `cast` takes the slice's element type, and
// writes through the slice reach the bytes. Native only: the interpreter
// does not reinterpret a list's values through a cast pointer.
func TestBuildRawSliceCastFromWant(t *testing.T) {
	src := `
use std::mem::MaybeUninit;
use std::ptr::NonNull;
use std::slice;
#[derive(Clone, Copy, Debug)]
#[repr(transparent)]
struct Tag(u8);
struct Inner { ctrl: NonNull<u8>, n: usize }
impl Inner {
    fn ctrl_slice(&mut self) -> &mut [MaybeUninit<Tag>] {
        unsafe { slice::from_raw_parts_mut(self.ctrl.as_ptr().cast(), self.n) }
    }
}
fn main() {
    let mut bytes = [1u8, 2, 3];
    let mut t = Inner { ctrl: NonNull::new(bytes.as_mut_ptr()).unwrap(), n: 3 };
    let s = t.ctrl_slice();
    s[1] = MaybeUninit::new(Tag(9));
    println!("{:?} {}", unsafe { s[0].assume_init() }, s.len());
    println!("{:?}", bytes);
}
`
	out, code := buildAndRun(t, "raw_slice_cast", src, false)
	if want := "Tag(1) 3\n[1, 9, 3]\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `NumCast::from(1).unwrap()` / `let b: Option<u8> = NumCast::from(300)`:
// a trait function without self takes Self from the expected type (through
// unwrap's Option payload). Native only: the interpreter dispatches on the
// whole expected type (`Option<u8>`), not the payload.
func TestBuildTraitAssocSelfFromWant(t *testing.T) {
	src := `
pub trait NumCast: Sized {
    fn from(i: i32) -> Option<Self>;
}
impl NumCast for f32 {
    fn from(i: i32) -> Option<f32> { Some(i as f32) }
}
impl NumCast for u8 {
    fn from(i: i32) -> Option<u8> { u8::try_from(i).ok() }
}
fn one<T: NumCast + PartialEq>(n: T) -> bool {
    n == NumCast::from(1).unwrap()
}
fn main() {
    let a: f32 = NumCast::from(2).unwrap();
    let b: Option<u8> = NumCast::from(300);
    println!("{} {:?} {} {}", a, b, one(1f32), one(2u8));
}
`
	out, code := buildAndRun(t, "trait_assoc_self_want", src, false)
	if want := "2 None true false\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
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

func TestBuildWave5Features(t *testing.T) {
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("no cc compiler available")
	}
	// Part 1: Concurrency & Networking (POSIX threads, Mutex, RwLock, Atomics, mpsc, Tcp)
	if runtime.GOOS != "windows" {
		concSrc := `
use std::io::{Read, Write};
use std::net::{Shutdown, TcpListener, TcpStream};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{mpsc, Arc, Mutex, RwLock};
use std::thread;

fn main() {
    // 1. Arc<Mutex<i32>> across 4 OS threads
    let mu = Arc::new(Mutex::new(0i32));
    let mut handles = Vec::new();
    for _ in 0..4 {
        let m = Arc::clone(&mu);
        handles.push(thread::spawn(move || {
            for _ in 0..5000 {
                let mut g = m.lock().unwrap();
                *g += 1;
            }
            5000i32
        }));
    }
    let mut join_sum = 0i32;
    for h in handles {
        join_sum += h.join().unwrap();
    }
    let mu_val = *mu.lock().unwrap();

    // 2. Arc<AtomicUsize> + CAS across 4 OS threads
    let atom = Arc::new(AtomicUsize::new(0));
    let mut ahandles = Vec::new();
    for _ in 0..4 {
        let a = Arc::clone(&atom);
        ahandles.push(thread::spawn(move || {
            for _ in 0..5000 {
                a.fetch_add(1, Ordering::SeqCst);
            }
        }));
    }
    for h in ahandles {
        h.join().unwrap();
    }
    let cas_ok = atom.compare_exchange(20000, 21000, Ordering::SeqCst, Ordering::Relaxed).is_ok();
    let atom_val = atom.load(Ordering::SeqCst);

    // 3. RwLock
    let rw = RwLock::new(vec![1i32, 2, 3]);
    rw.write().unwrap().push(4);
    let rw_len = rw.read().unwrap().len();

    // 4. Multi-producer mpsc::channel with RAII Sender drop closing channel
    let (tx, rx) = mpsc::channel::<i32>();
    let tx1 = tx.clone();
    let tx2 = tx;
    let t1 = thread::spawn(move || {
        for i in 1..=5 {
            tx1.send(i).unwrap();
        }
    });
    let t2 = thread::spawn(move || {
        for i in 6..=10 {
            tx2.send(i).unwrap();
        }
    });
    let mut chan_sum = 0;
    while let Ok(v) = rx.recv() {
        chan_sum += v;
    }
    t1.join().unwrap();
    t2.join().unwrap();

    // 5. Loopback TCP listener + client across threads
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let addr = listener.local_addr().unwrap();
    let srv = thread::spawn(move || {
        let (mut stream, _) = listener.accept().unwrap();
        let mut buf = [0u8; 32];
        let n = stream.read(&mut buf).unwrap();
        stream.write_all(&buf[..n]).unwrap();
        stream.shutdown(Shutdown::Both).unwrap();
    });
    let mut cli = TcpStream::connect(addr).unwrap();
    cli.write_all(b"hello_tcp").unwrap();
    cli.shutdown(Shutdown::Write).unwrap();
    let mut resp = [0u8; 32];
    let n = cli.read(&mut resp).unwrap();
    srv.join().unwrap();
    let echoed = std::str::from_utf8(&resp[..n]).unwrap().to_string();

    println!("mu={} join={} atom={} cas={} rw={} chan={} tcp={}",
        mu_val, join_sum, atom_val, cas_ok, rw_len, chan_sum, echoed);
}
`
		got, code := buildAndRun(t, "wave5_conc_opt", concSrc, true)
		want := "mu=20000 join=20000 atom=21000 cas=true rw=4 chan=55 tcp=hello_tcp\n"
		if code != 0 || got != want {
			t.Fatalf("wave5 concurrency/net mismatch (code=%d):\ngot:  %q\nwant: %q", code, got, want)
		}
	}

	// Part 2: Low-level unsafe, cells, From/?, TypeAlias defaults, const patterns, chained iters, slice ops
	coreSrc := `
use std::cell::{Cell, UnsafeCell};
use std::marker::PhantomData;
use std::mem::{ManuallyDrop, MaybeUninit};
use std::ptr;

#[derive(Debug)]
struct InnerErr(i32);

#[derive(Debug)]
struct OuterErr(i32);

impl From<InnerErr> for OuterErr {
    fn from(e: InnerErr) -> Self {
        OuterErr(e.0 * 10)
    }
}

type MyResult<T, E = OuterErr> = Result<T, E>;

fn may_fail(flag: bool) -> Result<i32, InnerErr> {
    if flag { Ok(7) } else { Err(InnerErr(3)) }
}

fn propagate(flag: bool) -> MyResult<i32> {
    let v = may_fail(flag)?;
    Ok(v + 1)
}

#[derive(Copy, Clone)]
struct Wrap(WrapInner);

#[derive(Copy, Clone)]
struct WrapInner {
    f: fn(Wrap) -> i32,
    v: i32,
    _m: PhantomData<u8>,
}

fn eval_wrap(w: Wrap) -> i32 { w.0.v + 5 }

const MODE_A: usize = 0;
const MODE_B: usize = 1;

fn pick_mode(m: usize) -> i32 {
    match m {
        MODE_A => 100,
        MODE_B => 200,
        _ => 300,
    }
}

fn main() {
    // 1. MaybeUninit + ManuallyDrop + ptr ops
    let mut buf: [MaybeUninit<u8>; 4] = MaybeUninit::uninit_array();
    buf[0].write(b'r');
    buf[1].write(b'u');
    buf[2].write(b's');
    buf[3].write(b't');
    let mut dst = [0u8; 4];
    unsafe {
        ptr::copy_nonoverlapping(buf.as_ptr() as *const u8, dst.as_mut_ptr(), 4);
    }
    let md = ManuallyDrop::new(42i32);
    let md_v = ManuallyDrop::into_inner(md);

    // 2. UnsafeCell + Cell::from_mut + as_slice_of_cells + Cell::take
    let uc = UnsafeCell::new(10i32);
    unsafe { *uc.get() += 5; }
    let mut arr = [1u8, 2, 3, 4];
    let cells = Cell::from_mut(&mut arr[..]).as_slice_of_cells();
    cells[1].set(cells[0].get() + cells[2].get());
    let c = Cell::new(99i32);
    let taken = c.take();

    // 3. ? From conversion + TypeAlias default E = OuterErr
    let r1 = propagate(true);
    let r2 = propagate(false);

    // 4. Const patterns + recursive fn-ptr struct + PhantomData
    let w = Wrap(WrapInner { f: eval_wrap, v: 37, _m: PhantomData });
    let wv = (w.0.f)(w);

    // 5. Chained iterators: take_while + rev + count, zip + skip, rev + enumerate + fold, Option::zip
    let nums = [0u8, 0, 5, 3, 0, 0];
    let trailing_zeros = nums.iter().rev().take_while(|&x| *x == 0).count();
    let a = [10i32, 20, 30, 40];
    let mut b = [0i32; 5];
    for (&av, bv) in a.iter().zip(b[1..].iter_mut()).skip(1) {
        *bv = av + 1;
    }
    let folded = [1i32, 2, 3].iter().rev().enumerate().fold(0i32, |acc, (i, &x)| acc + (i as i32 + 1) * x);
    let oz = Some(10i32).zip(Some(20i32));

    // 6. Slice methods + bit manipulation
    let mut s = [1u8, 2, 3, 4, 5];
    (&mut s[..]).copy_within(0..3, 2);
    let rep = b"ab".repeat(3);
    let rev16 = 0b1011_0000_0000_0001u16.reverse_bits();

    println!("ptr={:?} md={} uc={} arr={:?} cell=({},{}) prop=({:?},{:?}) modes=({},{},{}) wrap={} tz={} b={:?} fold={} oz={:?} cw={:?} rep={:?} rev={}",
        dst, md_v, uc.into_inner(), arr, taken, c.get(), r1, r2,
        pick_mode(0), pick_mode(1), pick_mode(2), wv,
        trailing_zeros, b, folded, oz, s, rep, rev16);
}
`
	wantCore := "ptr=[114, 117, 115, 116] md=42 uc=15 arr=[1, 4, 3, 4] cell=(99,0) prop=(Ok(8),Err(OuterErr(30))) modes=(100,200,300) wrap=42 tz=2 b=[0, 0, 21, 31, 41] fold=10 oz=Some((10, 20)) cw=[1, 2, 1, 2, 3] rep=[97, 98, 97, 98, 97, 98] rev=32781\n"
	for _, opt := range []bool{false, true} {
		name := "wave5_core_dbg"
		if opt {
			name = "wave5_core_opt"
		}
		got, code := buildAndRun(t, name, coreSrc, opt)
		if code != 0 || got != wantCore {
			t.Fatalf("%s mismatch (code=%d):\ngot:  %q\nwant: %q", name, code, got, wantCore)
		}
	}
}

func TestBuildWave6Features(t *testing.T) {
	src := `
use std::borrow::Cow;
use std::collections::{BTreeMap, HashMap};
use std::collections::hash_map::Entry;
use std::marker::PhantomData;
use std::num::FpCategory;
use std::process::Command;

// 1. Native C11 union
#[repr(C)]
union RawVal {
    i: i64,
    b: [u8; 8],
}

// 2. Struct-level const generic + inner-block const shadowing isolation
struct ConstTag<const V: u64>;
impl<const V: u64> ConstTag<V> {
    fn new() -> Self { ConstTag }
    fn get(&self) -> u64 { V }
}

fn const_shadow_check(flag: bool) -> usize {
    const SHIFT: usize = 6;
    if flag {
        const SHIFT: usize = 34;
        return SHIFT;
    }
    SHIFT
}

// 3. Multi-impl From<T> dispatch (i32 vs f64)
enum Val {
    Int(i32),
    Float(f64),
}
impl From<i32> for Val {
    fn from(v: i32) -> Self { Val::Int(v) }
}
impl From<f64> for Val {
    fn from(v: f64) -> Self { Val::Float(v) }
}

// 4. PhantomData<T> retains generic T for trait dispatch
trait TagName {
    fn tag() -> &'static str;
}
impl TagName for i32 {
    fn tag() -> &'static str { "i32" }
}
impl TagName for bool {
    fn tag() -> &'static str { "bool" }
}
trait Seed {
    fn run(self) -> &'static str;
}
impl<T: TagName> Seed for PhantomData<T> {
    fn run(self) -> &'static str { T::tag() }
}

// 5. Distinct function-local statics with identical names
fn local_static_a() -> i32 {
    static VAL: i32 = 111;
    VAL
}
fn local_static_b() -> i32 {
    static VAL: i32 = 222;
    VAL
}

// 6. Self-capturing closure + impl Fn APIT
struct Adder { base: i32 }
impl Adder {
    fn apply(&self, f: impl Fn(i32) -> i32) -> i32 {
        let g = move |x: i32| f(x) + self.base;
        g(5)
    }
}

fn main() {
    // Process Command
    let out = Command::new("sh").arg("-c").arg("printf hello_cmd").output().unwrap();
    let cmd_s = String::from_utf8(out.stdout).unwrap();

    // HashMap Entry API + &str lookup on HashMap<String, i32> + BTreeMap sorted iter
    let mut hm: HashMap<String, i32> = HashMap::new();
    match hm.entry(String::from("k")) {
        Entry::Vacant(v) => { v.insert(10); }
        Entry::Occupied(_) => {}
    }
    match hm.entry(String::from("k")) {
        Entry::Occupied(mut o) => { *o.get_mut() += 5; }
        Entry::Vacant(_) => {}
    }
    let hm_v = *hm.get("k").unwrap();

    let mut bm: BTreeMap<String, i32> = BTreeMap::new();
    bm.insert(String::from("c"), 3);
    bm.insert(String::from("a"), 1);
    bm.insert(String::from("b"), 2);
    let mut order = String::new();
    for (k, v) in bm.iter() {
        order.push_str(k);
        order.push_str(&v.to_string());
    }

    // Union
    let u = RawVal { i: 0x0102_0304_0506_0708i64 };
    let lo_byte = unsafe { u.b[0] };

    // Const generic + const shadow
    let ct: ConstTag<0x1234> = ConstTag::new();
    let sh = (const_shadow_check(false), const_shadow_check(true));

    // Multi-impl From<T>
    let vf = Val::from(3.25f64);
    let vi = Val::from(7i32);
    let (f_val, i_val) = match (vf, vi) {
        (Val::Float(f), Val::Int(i)) => (f, i),
        _ => (0.0, 0),
    };

    // PhantomData<T>
    let pt = (PhantomData::<i32>.run(), PhantomData::<bool>.run());

    // Local statics
    let ls = (local_static_a(), local_static_b());

    // Cow + Display + char::to_digit/from_u32 + slice::Iter::any in-place
    let cow: Cow<str> = Cow::from(String::from("cow_ok"));
    let d16 = char::from_u32(0x66).unwrap().to_digit(16).unwrap();
    let bytes = b"ab%20cd";
    let mut it = bytes.iter();
    let found_pct = it.any(|&b| b == b'%');
    let rem_len = it.len();

    // Stdlib helpers: classify, u128/i128 fmt, split/find/rfind, Result::ok, bool::then, APIT
    let is_norm = match 2.5f64.classify() { FpCategory::Normal => true, _ => false };
    let big_u: u128 = 340282366920938463463374607431768211455u128;
    let neg_i: i128 = -12345678901234567890123456789i128;
    let words: Vec<&str> = "  one   two\tthree ".split_whitespace().collect();
    let ok_v = Ok::<i32, &str>(42).ok().unwrap();
    let th = true.then(|| 99i32).unwrap();
    let add = Adder { base: 10 };
    let ap = add.apply(|x| x * 2);

    println!("cmd={} ok={} hm={} bm={} u={} ct={:#x} sh={:?} from=({},{}) pt={:?} ls={:?} cow={} d16={} pct=({},{}) norm={} big={} neg={} w={} misc=({},{},{})",
        cmd_s, out.status.success(), hm_v, order, lo_byte, ct.get(), sh, f_val, i_val,
        pt, ls, cow, d16, found_pct, rem_len, is_norm, big_u, neg_i, words.join("-"),
        ok_v, th, ap);
}
`
	want := "cmd=hello_cmd ok=true hm=15 bm=a1b2c3 u=8 ct=0x1234 sh=(6, 34) from=(3.25,7) pt=(\"i32\", \"bool\") ls=(111, 222) cow=cow_ok d16=15 pct=(true,4) norm=true big=340282366920938463463374607431768211455 neg=-12345678901234567890123456789 w=one-two-three misc=(42,99,20)\n"
	for _, opt := range []bool{false, true} {
		name := "wave6_dbg"
		if opt {
			name = "wave6_opt"
		}
		got, code := buildAndRun(t, name, src, opt)
		if code != 0 || got != want {
			t.Fatalf("%s mismatch (code=%d):\ngot:  %q\nwant: %q", name, code, got, want)
		}
	}
}

func TestBuildWave7Features(t *testing.T) {
	// Comprehensive Wave 7 regression test:
	// - Deref/DerefMut auto-deref methods, indexing, slicing, and .len()
	// - Inductive generic associated consts + QSelf <() as Trait>::ASSOC
	// - SystemTime / UNIX_EPOCH / Duration::new / subsec_nanos / duration_since
	// - core::num::Wrapping<T> (aliased import, ops, .0)
	// - NonNull + alloc/dealloc/Layout + &STATIC vtable (non-dangling!)
	// - ManuallyDrop + by-value self + ptr::write exact Drop count
	// - IIFE closures with `return` + `?` + Result::unwrap_or_else
	// - Borrow::borrow, AsMut::as_mut, chunks_exact_mut/into_remainder, slice::splitn
	// - String::extend, String::from_utf8_lossy -> Cow<str>, String + &str, String += &str
	// - u128::to_be_bytes, checked_shl/shr, is_ascii, slice::from_ref, mem::needs_drop
	// - Vec::insert / Vec::swap_remove, for x in &mut dyn Iterator
	// - Impl method calling same-named free function
	src := `
use std::alloc::{alloc, dealloc, Layout};
use std::borrow::{Borrow, Cow};
use std::marker::PhantomData;
use std::mem::{self, ManuallyDrop};
use std::num::Wrapping as W;
use std::ops::{Deref, DerefMut};
use std::ptr::{self, NonNull};
use std::slice;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, UNIX_EPOCH};

struct Buf([u8; 4]);
impl Deref for Buf {
    type Target = [u8];
    fn deref(&self) -> &[u8] { &self.0 }
}
impl DerefMut for Buf {
    fn deref_mut(&mut self) -> &mut [u8] { &mut self.0 }
}

trait Unsigned { const USIZE: usize; }
struct UTerm;
struct B0;
struct B1;
struct UInt<U, B>(PhantomData<(U, B)>);
impl Unsigned for UTerm { const USIZE: usize = 0; }
impl<U: Unsigned> Unsigned for UInt<U, B0> { const USIZE: usize = U::USIZE * 2; }
impl<U: Unsigned> Unsigned for UInt<U, B1> { const USIZE: usize = U::USIZE * 2 + 1; }
type U5 = UInt<UInt<UInt<UTerm, B1>, B0>, B1>;

trait UnitConst { const TAG: i32; }
impl UnitConst for () { const TAG: i32 = 99; }

struct Vtable { f: fn(i32) -> i32 }
fn add_ten(x: i32) -> i32 { x + 10 }
static VT: Vtable = Vtable { f: add_ten };
fn get_vt() -> &'static Vtable { &VT }

static DROPS: AtomicUsize = AtomicUsize::new(0);
struct Guard { id: i32 }
impl Drop for Guard {
    fn drop(&mut self) {
        DROPS.fetch_add(1, Ordering::SeqCst);
    }
}
impl Guard {
    fn consume(self) -> i32 {
        let g = ManuallyDrop::new(self);
        g.id
    }
}

fn helper(x: &mut i32, d: i32) { *x += d; }
struct Counter { val: i32 }
impl Counter {
    fn helper(&mut self, d: i32) -> &mut Self {
        helper(&mut self.val, d);
        self
    }
}

fn sum_dyn(it: &mut dyn Iterator<Item = i32>) -> i32 {
    let mut s = 0;
    for x in it { s += x; }
    s
}

fn main() {
    // 1. Deref / DerefMut
    let mut b = Buf([1, 2, 3, 4]);
    b.copy_from_slice(&[10, 20, 30, 40]);
    let deref_v = (b.len(), b[2], b[1..3].len());

    // 2. Inductive generic assoc const + <() as Trait>::TAG
    let u5 = U5::USIZE;
    let utag = <() as UnitConst>::TAG;

    // 3. SystemTime / UNIX_EPOCH / Duration
    let t = UNIX_EPOCH + Duration::new(100, 500_000_000);
    let dur = t.duration_since(UNIX_EPOCH).unwrap();
    let tm = (dur.as_secs(), dur.subsec_nanos(), t > UNIX_EPOCH);

    // 4. Wrapping<u32>
    let mut w = W(0xFFFF_FFFEu32);
    w += W(5u32);
    let w2 = (w ^ (w << 1)).0;

    // 5. NonNull + alloc/dealloc/Layout + &STATIC vtable
    let vt_res = (get_vt().f)(32);
    let raw_b = unsafe {
        let lay = Layout::from_size_align(4, 1).unwrap();
        let p = NonNull::new(alloc(lay)).unwrap();
        p.as_ptr().write(77u8);
        let v = *p.as_ref();
        dealloc(p.as_ptr(), lay);
        v
    };

    // 6. ManuallyDrop + by-value self + ptr::write exact drop count
    let g1 = Guard { id: 5 };
    let gid = g1.consume();
    let drops_after_consume = DROPS.load(Ordering::SeqCst);
    {
        let mut slot = mem::MaybeUninit::<Guard>::uninit();
        unsafe {
            ptr::write(slot.as_mut_ptr(), Guard { id: 9 });
            let g2 = slot.assume_init();
            assert_eq!(g2.id, 9);
        }
    }
    let drops_after_scope = DROPS.load(Ordering::SeqCst);

    // 7. IIFE closure with return + unwrap_or_else
    let iife_ok: i32 = (|| {
        if false { return Err("bad"); }
        return Ok(123i32);
    })().unwrap_or_else(|_| -1);
    let iife_err: i32 = (|| {
        if true { return Err("bad"); }
        return Ok(123i32);
    })().unwrap_or_else(|_| -7);

    // 8. Borrow, AsMut, chunks_exact_mut/into_remainder, slice::splitn
    let pair = ("k", "v");
    let (pk, pv) = pair.borrow();
    let mut arr = [0u8; 6];
    let mut ch = arr.as_mut().chunks_exact_mut(4);
    for c in &mut ch { c.copy_from_slice(&[1, 2, 3, 4]); }
    ch.into_remainder().copy_from_slice(&[5, 6]);
    let raw: &[u8] = b"a=b=c";
    let mut sp = raw.splitn(2, |&x| x == b'=');
    let sp1 = std::str::from_utf8(sp.next().unwrap()).unwrap();
    let sp2 = std::str::from_utf8(sp.next().unwrap()).unwrap();

    // 9. String::extend, from_utf8_lossy -> Cow, String + &str / += &str
    let mut s = String::from("hi");
    s += " ";
    let mut s2 = s + "there";
    s2.extend(["!", "?"]);
    let cow_tag = match String::from_utf8_lossy(b"ok") {
        Cow::Borrowed(x) => x,
        Cow::Owned(_) => "owned",
    };

    // 10. u128::to_be_bytes, checked_shl/shr, is_ascii, slice::from_ref, needs_drop, Vec insert/swap_remove
    let be128 = 1u128.to_be_bytes();
    let sh = (1usize.checked_shl(3).unwrap(), 1usize.checked_shl(100).is_none());
    let asc = "abc".is_ascii();
    let fref = slice::from_ref(&be128[15])[0];
    let nd = (mem::needs_drop::<i32>(), mem::needs_drop::<Guard>());
    let mut v = vec![10, 30, 40];
    v.insert(1, 20);
    let sr = v.swap_remove(0);

    // 11. dyn Iterator + same-named free fn
    let dsum = sum_dyn(&mut vec![1, 2, 3, 4].into_iter());
    let mut ctr = Counter { val: 5 };
    ctr.helper(7);

    println!("deref={:?} u5={} utag={} tm={:?} w=({},{}) vt={} raw={} g=({},{},{}) iife=({},{}) p={}{} arr={:?} sp={}|{} s={} cow={} be128=({},{}) sh={:?} asc={} fref={} nd={:?} v=({},{:?}) dsum={} ctr={}",
        deref_v, u5, utag, tm, w.0, w2, vt_res, raw_b, gid, drops_after_consume, drops_after_scope,
        iife_ok, iife_err, pk, pv, arr, sp1, sp2, s2, cow_tag, be128.len(), be128[15], sh, asc, fref, nd,
        sr, v, dsum, ctr.val);
}
`
	want := "deref=(4, 30, 2) u5=5 utag=99 tm=(100, 500000000, true) w=(3,5) vt=42 raw=77 g=(5,0,1) iife=(123,-7) p=kv arr=[1, 2, 3, 4, 5, 6] sp=a|b=c s=hi there!? cow=ok be128=(16,1) sh=(8, true) asc=true fref=1 nd=(false, true) v=(10,[40, 20, 30]) dsum=10 ctr=12\n"
	for _, opt := range []bool{false, true} {
		name := "wave7_dbg"
		if opt {
			name = "wave7_opt"
		}
		got, code := buildAndRun(t, name, src, opt)
		if code != 0 || got != want {
			t.Fatalf("%s mismatch (code=%d):\ngot:  %q\nwant: %q", name, code, got, want)
		}
	}
}

func TestBuildWave8Features(t *testing.T) {
	src := `
use std::collections::HashSet;
use std::ffi::CString;
use std::fmt;
use std::mem::ManuallyDrop;
use std::ops::Deref;
use std::rc::Rc;
use std::sync::atomic::{AtomicI32, Ordering};

const BIG_U128: u128 = 0x1234_5678_9abc_def0_fedc_ba98_7654_3210u128;

static W8_DROPS: AtomicI32 = AtomicI32::new(0);

struct Track(i32);
impl Drop for Track {
    fn drop(&mut self) {
        W8_DROPS.fetch_add(1, Ordering::SeqCst);
    }
}

#[derive(Clone)]
struct CowVec {
    inner: Rc<Vec<i32>>,
    tags: Vec<String>,
    boxed: Box<i32>,
}

trait Compute {
    fn val(&self) -> i32;
}

struct Adder(i32);
impl Compute for Adder {
    fn val(&self) -> i32 { self.0 + 10 }
}

struct DynHolder {
    inner: Box<dyn Compute>,
}
impl Deref for DynHolder {
    type Target = dyn Compute;
    fn deref(&self) -> &dyn Compute { &*self.inner }
}

struct NoDropBox<T: ?Sized>(ManuallyDrop<Box<T>>);
impl<T: ?Sized> NoDropBox<T> {
    fn new(v: Box<T>) -> Self { NoDropBox(ManuallyDrop::new(v)) }
}

fn make_boxed_dyn(x: i32) -> Box<dyn Compute> {
    Box::new(Adder(x))
}

fn consume_track(t: Track) -> i32 {
    t.0
}

fn advance_str(s: &mut &str, n: usize) {
    *s = &s[n..];
}

#[derive(Debug, PartialEq, Eq)]
struct Ver(i32, i32);
impl PartialOrd for Ver {
    fn partial_cmp(&self, other: &Self) -> Option<std::cmp::Ordering> {
        match self.0.cmp(&other.0) {
            std::cmp::Ordering::Equal => Some(self.1.cmp(&other.1)),
            ord => Some(ord),
        }
    }
}

struct ConstImplTarget(i32);
const _: () = {
    impl fmt::Display for ConstImplTarget {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            write!(f, "CIT({})", self.0)
        }
    }
};

macro_rules! hyg_pair {
    ($a:expr, $b:expr) => {{
        match $a {
            arg => match $b {
                arg_b => format!("{}:{}", arg, arg_b),
            }
        }
    }};
}

macro_rules! hyg_shadow {
    ($x:expr, $body:expr) => {{
        match $x {
            arg => {
                let _ = arg;
                $body
            }
        }
    }};
}

fn main() {
    // 1. u128 constant (no 64-bit truncation)
    let hi = (BIG_U128 >> 64) as u64;
    let lo = BIG_U128 as u64;

    // 2. Deep #[derive(Clone)] with Rc COW + Vec<String> + Box
    let mut a = CowVec {
        inner: Rc::new(vec![1, 2, 3]),
        tags: vec![String::from("x")],
        boxed: Box::new(42),
    };
    let mut b = a.clone();
    Rc::make_mut(&mut b.inner).push(4);
    b.tags.push(String::from("y"));
    *b.boxed = 99;
    let cow_ok = a.inner.len() == 3 && b.inner.len() == 4 && a.tags.len() == 1 && b.tags.len() == 2 && *a.boxed == 42 && *b.boxed == 99;

    // 3. Owned Box<dyn Trait> + Deref -> &dyn Trait (borrowed not dropped) + NoDropBox
    let dh = DynHolder { inner: make_boxed_dyn(5) };
    let dv1 = dh.val();
    let dv2 = dh.val();
    let ndb = NoDropBox::new(Box::new(Adder(7)));
    let _ = ndb;

    // 4. ManuallyDrop + move tracking across if/match/call/closure
    let mut md = ManuallyDrop::new(Track(1));
    let _ = &mut md;
    let d0 = W8_DROPS.load(Ordering::SeqCst);
    let inner_t = ManuallyDrop::into_inner(md);
    let tv = consume_track(inner_t);
    let d1 = W8_DROPS.load(Ordering::SeqCst);
    let picked = if true {
        Track(2)
    } else {
        Track(3)
    };
    let matched = match Some(picked) {
        Some(t) => t,
        None => Track(4),
    };
    let from_cl = Some(matched).map(|t| t).unwrap();
    let mv = consume_track(from_cl);
    let d2 = W8_DROPS.load(Ordering::SeqCst);

    // 5. &mut &str mutation + slice.iter().any() preserves slice.len()
    let mut cur = "abcdef";
    advance_str(&mut cur, 2);
    let items: &[i32] = &[10, 20, 30];
    let has20 = items.iter().any(|&x| x == 20);
    let len_after = items.len();

    // 6. Hygienic macro_rules! bindings
    let arg = "outer";
    let h1 = hyg_shadow!("inner", arg);
    let h2 = hyg_pair!(1, 2);

    // 7. const _: () = { impl Display ... };
    let cit = format!("{}", ConstImplTarget(77));

    // 8. find_map, flatten, Option::filter, first_chunk/last_chunk, PartialOrd, char::encode_utf8/16, CString, clone_from, HashSet<&str>, Vec::extend(Option)
    let fm: Option<i32> = [1, 2, 3, 4].iter().find_map(|&x| if x > 2 { Some(x * 10) } else { None });
    let flat: Vec<i32> = vec![vec![1, 2], vec![3]].into_iter().flatten().collect();
    let opt_f = Some(8i32).filter(|&x| x > 5);
    let fc = items.first_chunk::<2>().copied();
    let lc = items.last_chunk::<2>().copied();
    let ord_ok = Ver(1, 2) < Ver(1, 3) && Ver(2, 0) > Ver(1, 9) && Ver(1, 2) <= Ver(1, 2) && Ver(1, 2) >= Ver(1, 2);
    let mut u8buf = [0u8; 4];
    let u8s = 'é'.encode_utf8(&mut u8buf);
    let mut u16buf = [0u16; 2];
    let u16s = 'A'.encode_utf16(&mut u16buf);
    let cstr_ok = CString::new("hello").is_ok() && CString::new("a\0b").is_err();
    let mut cf = vec![1, 2];
    cf.clone_from(&vec![7, 8, 9]);
    let mut hs: HashSet<&str> = HashSet::new();
    hs.insert("alpha");
    let hs_ok = hs.contains("alpha") && !hs.contains("beta");
    let mut ev = vec![1];
    ev.extend(Some(2));
    ev.extend(None::<i32>);

    println!("u128={:x}:{:x} cow={} dyn=({},{}) drops=({},{},{},{},{}) str={} slice=({},{}) hyg=({},{}) cit={} fm={:?} flat={:?} of={:?} ch=({:?},{:?}) ord={} enc=({},{}) cstr={} cf={:?} hs={} ev={:?}",
        hi, lo, cow_ok, dv1, dv2, d0, tv, d1, mv, d2, cur, has20, len_after, h1, h2, cit,
        fm, flat, opt_f, fc, lc, ord_ok, u8s.len(), u16s[0], cstr_ok, cf, hs_ok, ev);
}
`
	want := "u128=123456789abcdef0:fedcba9876543210 cow=true dyn=(15,15) drops=(0,1,1,2,2) str=cdef slice=(true,3) hyg=(outer,1:2) cit=CIT(77) fm=Some(30) flat=[1, 2, 3] of=Some(8) ch=(Some([10, 20]),Some([20, 30])) ord=true enc=(2,65) cstr=true cf=[7, 8, 9] hs=true ev=[1, 2]\n"
	for _, opt := range []bool{false, true} {
		name := "wave8_dbg"
		if opt {
			name = "wave8_opt"
		}
		got, code := buildAndRun(t, name, src, opt)
		if code != 0 || got != want {
			t.Fatalf("%s mismatch (code=%d):\ngot:  %q\nwant: %q", name, code, got, want)
		}
	}
}

// Wave 9: url/idna/icu crate-graph features — slice-newtype DSTs, impl Iterator
// adapters, const-generic impls, checked integer conversions, inherent-vs-trait
// method priority, derived ordering, user Debug impls through containers.
func TestBuildWave9Features(t *testing.T) {
	src := `use std::convert::TryFrom;
use std::fmt;
use std::mem::MaybeUninit;
use std::net::Ipv6Addr;
use std::ops::{Deref, DerefMut};

trait Array {
    fn size() -> usize;
}
impl<T, const N: usize> Array for [T; N] {
    fn size() -> usize {
        N
    }
}
fn cap<A: Array>() -> usize {
    A::size()
}

struct Small<T> {
    data: Vec<T>,
}
impl<T> Deref for Small<T> {
    type Target = [T];
    fn deref(&self) -> &[T] {
        &self.data
    }
}
impl<T> DerefMut for Small<T> {
    fn deref_mut(&mut self) -> &mut [T] {
        &mut self.data
    }
}
impl<'a, T> IntoIterator for &'a mut Small<T> {
    type IntoIter = std::slice::IterMut<'a, T>;
    type Item = &'a mut T;
    fn into_iter(self) -> Self::IntoIter {
        self.iter_mut()
    }
}

#[repr(transparent)]
struct Zs([u16]);
impl Zs {
    const fn from_slice(s: &[u16]) -> &Zs {
        unsafe { &*(s as *const [u16] as *const Zs) }
    }
    fn split_first(&self) -> Option<(u16, &Zs)> {
        match self.0.split_first() {
            Some((f, rest)) => Some((*f, Zs::from_slice(rest))),
            None => None,
        }
    }
    fn iter(&self) -> impl Iterator<Item = u16> + '_ {
        self.0.iter().copied()
    }
}
const EMPTY: &Zs = Zs::from_slice(&[]);

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
struct Ccc(u8);

#[derive(Debug, PartialEq, PartialOrd)]
enum Ev {
    A(i32),
    B { s: String },
}

struct Hex(u8);
impl fmt::Debug for Hex {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "0x{:02x}", self.0)
    }
}

struct Input<'i> {
    chars: std::str::Chars<'i>,
}
impl Iterator for Input<'_> {
    type Item = char;
    fn next(&mut self) -> Option<char> {
        self.chars.by_ref().find(|&c| !matches!(c, '\t' | '\n'))
    }
}

enum Data<A> {
    Inline(MaybeUninit<A>),
}

fn decomp(s: &Zs) -> (u16, usize) {
    let (starter, tail) = s.split_first().map_or_else(|| (0, EMPTY), |(f, t)| (f, t));
    let mut buf: Vec<u16> = Vec::new();
    buf.extend(tail.iter().map(|u| u + 1));
    (starter, buf.len())
}

fn main() {
    // slices, iterators, sorting
    let mut s = ['a', 'b', 'c'];
    if let Some((first, rest)) = s.split_first_mut() {
        *first = 'x';
        rest[0] = 'y';
    }
    if let Some((last, _)) = s.split_last_mut() {
        *last = 'q';
    }
    let v: Vec<u32> = vec![9, 4, 7, 4];
    let mn = v.iter().map(|&c| c).filter(|&c| c >= 5).min();
    let mut ins = vec![(Ccc(3), 'a'), (Ccc(1), 'b'), (Ccc(3), 'c'), (Ccc(0), 'd')];
    ins.sort_by_key(|p| p.0);
    let mut words = vec!["pear", "fig", "apple"];
    words.sort_by(|a, b| b.cmp(a));
    let mut sm = Small { data: vec![(0usize, 'a'), (3, 'b')] };
    for (idx, _) in &mut sm {
        *idx += 1;
    }
    println!("{:?} {:?} {:?} {:?} {:?} {:?}", s, mn, v.iter().max(), ins, words, sm.data);

    // generics, conversions, consts
    let n: u32 = <u32>::from_be_bytes([0, 0, 1, 2]);
    let r: &Ccc = <&Ccc>::try_from(&ins[0].0).unwrap();
    println!("{} {} {} {:?} {}", cap::<[u8; 8]>(), char::MAX as u32, n, r, char::is_whitespace(' '));
    println!("{} {:?} {:?}", u8::try_from(300i32).unwrap_err(), u32::try_from(-1i32).is_err(), i8::try_from(-128i64));

    // DST newtype, impl Iterator, tuple hints
    let data = [65u16, 66, 67];
    println!("{:?}", decomp(Zs::from_slice(&data)));
    let all: Vec<u16> = Zs::from_slice(&data).iter().collect();
    println!("{:?}", all);

    // ordering, Debug, strings
    println!("{} {} {}", (1, 'a') < (1, 'b'), Ev::A(5) < Ev::B { s: "a".into() }, Some(Ccc(1)) > None);
    println!("{:?} {:?}", Hex(255), vec![Some(Hex(10))]);
    let st = String::from("ab/cd e");
    let bad = |c| matches!(c, '/' | ' ');
    let sref: &str = &*st;
    println!("{:?} {:?} {:?} {}", st.find(bad), st.rfind(char::is_whitespace), "z".find(|c: char| c == 'q'), sref.len());
    let mut it = Input { chars: "a\tb\nc".chars() };
    let mut out = String::new();
    while let Some(c) = it.next() {
        out.push(c);
    }
    let d: Data<[u8; 4]> = Data::Inline(unsafe { MaybeUninit::uninit().assume_init() });
    let inline = matches!(d, Data::Inline(_));
    println!("{} {} {}", out, inline, Ipv6Addr::new(0, 0, 0, 0, 0, 0xffff, 0xc0a8, 1));
}
`
	want := "['x', 'y', 'q'] Some(7) Some(9) [(Ccc(0), 'd'), (Ccc(1), 'b'), (Ccc(3), 'a'), (Ccc(3), 'c')] [\"pear\", \"fig\", \"apple\"] [(1, 'a'), (4, 'b')]\n8 1114111 258 Ccc(0) true\nnumber too large to fit in target type true Ok(-128)\n(65, 2)\n[65, 66, 67]\ntrue true true\n0xff [Some(0x0a)]\nSome(2) Some(5) None 7\nabc true ::ffff:192.168.0.1\n"
	for _, opt := range []bool{false, true} {
		name := "wave9_dbg"
		if opt {
			name = "wave9_opt"
		}
		got, code := buildAndRun(t, name, src, opt)
		if code != 0 || got != want {
			t.Fatalf("%s mismatch (code=%d):\ngot:  %q\nwant: %q", name, code, got, want)
		}
	}
	assertMatchesInterp(t, "wave9_interp", src, false)
}

// A by-value pattern binding moves the payload out of the matched local; the
// local must not be dropped again, including late-initialized `let x;` locals.
func TestBuildPatternMoveNoDoubleDrop(t *testing.T) {
	src := `
struct Good(usize);
impl Drop for Good {
    fn drop(&mut self) {
        println!("dropping Good({})", self.0);
    }
}

enum E {
    Never(Good),
    Fine(Good),
}

fn main() {
    let next = E::Fine(Good(1));
    match next {
        E::Never(_) => println!("never"),
        E::Fine(_good) => println!("fine"),
    }
    let mut go = true;
    loop {
        let later;
        match go {
            true => later = E::Fine(Good(2)),
            false => break,
        }
        match later {
            E::Never(_) => break,
            E::Fine(_g) => go = false,
        }
    }
    println!("end");
}
`
	want := "fine\ndropping Good(1)\ndropping Good(2)\nend\n"
	for _, opt := range []bool{false, true} {
		got, code := buildAndRun(t, "pattern_move_drop", src, opt)
		if code != 0 || got != want {
			t.Fatalf("opt=%v mismatch (code=%d):\ngot:  %q\nwant: %q", opt, code, got, want)
		}
	}
}

// A generic method's type parameter that only later uses pin (an
// unannotated `let` matched through `tri!` and returned in a tuple) is
// inferred from those uses, as rustc does; output recorded from rustc.
func TestBuildInferGenericFromLaterUse(t *testing.T) {
	src := `
#[derive(Debug, Default)]
enum Field {
    #[default]
    A,
    B,
}
trait Access {
    fn next_element<T: Default + std::fmt::Debug>(&mut self) -> Result<Option<T>, String>;
}
struct S(u8);
impl Access for S {
    fn next_element<T: Default + std::fmt::Debug>(&mut self) -> Result<Option<T>, String> {
        self.0 += 1;
        if self.0 > 2 { Ok(None) } else { Ok(Some(T::default())) }
    }
}
macro_rules! tri {
    ($e:expr) => {
        match $e {
            Ok(v) => v,
            Err(e) => return Err(e),
        }
    };
}
fn visit<A: Access>(mut seq: A) -> Result<(Field, u8), String> {
    let tag = match tri!(seq.next_element()) {
        Some(tag) => tag,
        None => return Err("missing".to_string()),
    };
    Ok((tag, 7))
}
fn visit_late<A: Access>(mut seq: A) -> Result<(Field, u8), String> {
    let mut tag = None;
    while tag.is_none() {
        tag = tri!(seq.next_element());
    }
    match tag {
        None => Err("none".to_string()),
        Some(tag) => Ok((tag, 9)),
    }
}
fn main() {
    println!("{:?} {:?} {:?}", visit(S(0)), visit(S(5)), visit_late(S(0)));
    let _ = Field::B;
}
`
	want := "Ok((A, 7)) Err(\"missing\") Ok((A, 9))\n"
	for _, opt := range []bool{false, true} {
		got, code := buildAndRun(t, "infer_later_use", src, opt)
		if code != 0 || got != want {
			t.Fatalf("opt=%v mismatch (code=%d):\ngot:  %q\nwant: %q", opt, code, got, want)
		}
	}
}

// NonNull<A::Item> from `NonNull::new(alloc(..))?.cast()` is typed by its
// later use as an argument of a generic assoc fn in the same generic impl
// (smallvec's `SmallVecData::from_heap`); output recorded from rustc.
func TestBuildNonNullCastFromLaterUse(t *testing.T) {
	src := `use std::alloc::{alloc, dealloc, Layout};
use std::ptr::NonNull;

trait Array {
    type Item;
    fn size() -> usize;
}
impl<T, const N: usize> Array for [T; N] {
    type Item = T;
    fn size() -> usize {
        N
    }
}

struct Data<A: Array> {
    ptr: NonNull<A::Item>,
    len: usize,
}

impl<A: Array> Data<A> {
    fn from_heap(ptr: NonNull<A::Item>, len: usize) -> Data<A> {
        Data { ptr, len }
    }
}

struct Small<A: Array> {
    data: Option<Data<A>>,
}

impl<A: Array> Small<A>
where
    A::Item: Copy + std::fmt::Debug,
{
    fn grow(&mut self, v: A::Item, n: usize) -> Option<()> {
        let layout = Layout::array::<A::Item>(n).ok()?;
        let new_alloc = if n > 0 {
            NonNull::new(unsafe { alloc(layout) })?.cast()
        } else {
            return None;
        };
        self.data = Some(Data::from_heap(new_alloc, n));
        let d = self.data.as_ref().unwrap();
        for i in 0..n {
            unsafe { d.ptr.as_ptr().add(i).write(v) };
        }
        Some(())
    }
    fn show(&self) {
        let d = self.data.as_ref().unwrap();
        let s = unsafe { std::slice::from_raw_parts(d.ptr.as_ptr(), d.len) };
        println!("{:?} cap {}", s, A::size());
        unsafe { dealloc(d.ptr.as_ptr() as *mut u8, Layout::array::<A::Item>(d.len).unwrap()) };
    }
}

fn main() {
    let mut s: Small<[char; 4]> = Small { data: None };
    s.grow('x', 3).unwrap();
    s.show();
    let mut t: Small<[u64; 2]> = Small { data: None };
    t.grow(7, 2).unwrap();
    t.show();
}
`
	want := "['x', 'x', 'x'] cap 4\n[7, 7] cap 2\n"
	for _, opt := range []bool{false, true} {
		got, code := buildAndRun(t, "nonnull_cast", src, opt)
		if code != 0 || got != want {
			t.Fatalf("opt=%v mismatch (code=%d):\ngot:  %q\nwant: %q", opt, code, got, want)
		}
	}
}

// Zero-sized types take no bytes, as in Rust: PhantomData, fieldless
// structs and [T; 0] inside repr(C) structs keep byte-exact layouts, so a
// byte slice reinterpreted as nested blocks (generic_array / block_buffer)
// reads the right bytes. Output recorded from rustc.
func TestBuildZeroSizedLayout(t *testing.T) {
	src := `use std::marker::PhantomData;
use std::mem::size_of;

#[repr(C)]
struct Two<T> {
    a: T,
    b: T,
    _m: PhantomData<T>,
    _z: [T; 0],
}

#[repr(C)]
struct Four<T> {
    lo: Two<T>,
    hi: Two<T>,
}

struct Unit;

fn blocks(data: &[u8]) -> &[Four<u8>] {
    unsafe { std::slice::from_raw_parts(data.as_ptr() as *const Four<u8>, data.len() / 4) }
}

fn main() {
    println!(
        "{} {} {} {} {}",
        size_of::<PhantomData<u64>>(),
        size_of::<[u32; 0]>(),
        size_of::<Unit>(),
        size_of::<Two<u8>>(),
        size_of::<Four<u16>>()
    );
    for b in blocks(b"abcdefghij") {
        println!("{} {} {} {}", b.lo.a as char, b.lo.b as char, b.hi.a as char, b.hi.b as char);
    }
    let v: Vec<Unit> = (0..3).map(|_| Unit).collect();
    println!("{}", v.len());
}
`
	want := "0 0 0 2 8\na b c d\ne f g h\n3\n"
	for _, opt := range []bool{false, true} {
		got, code := buildAndRun(t, "zst_layout", src, opt)
		if code != 0 || got != want {
			t.Fatalf("opt=%v mismatch (code=%d):\ngot:  %q\nwant: %q", opt, code, got, want)
		}
	}
}

// `let k = m.vec([..]); Mach::u32x4x4::from_lanes([k, k, k, k])` (rand_chacha
// over ppv-lite86): k's type (the generic return V of `vec`) comes from the
// later array argument of a call through an associated type of a bound param.
// Native only: the interpreter does not infer a let from later uses.
func TestBuildLetHintFromAssocTypeCallArray(t *testing.T) {
	src := `
trait MultiLane<Lanes> {
    fn to_lanes(self) -> Lanes;
    fn from_lanes(lanes: Lanes) -> Self;
}

#[derive(Clone, Copy, Debug)]
struct U32x4([u32; 4]);
#[derive(Clone, Copy, Debug)]
struct X4<W>([W; 4]);

impl MultiLane<[u32; 4]> for U32x4 {
    fn to_lanes(self) -> [u32; 4] { self.0 }
    fn from_lanes(l: [u32; 4]) -> Self { U32x4(l) }
}
impl<W: Copy> MultiLane<[W; 4]> for X4<W> {
    fn to_lanes(self) -> [W; 4] { self.0 }
    fn from_lanes(l: [W; 4]) -> Self { X4(l) }
}

trait Machine: Sized + Copy {
    type u32x4: MultiLane<[u32; 4]> + Copy + std::fmt::Debug;
    type u32x4x4: MultiLane<[Self::u32x4; 4]> + Copy + std::fmt::Debug;
    fn vec<V, A>(self, a: A) -> V
    where
        V: MultiLane<A>,
    {
        V::from_lanes(a)
    }
}

#[derive(Clone, Copy)]
struct Gen;
impl Machine for Gen {
    type u32x4 = U32x4;
    type u32x4x4 = X4<U32x4>;
}

fn refill<Mach: Machine>(m: Mach) -> Mach::u32x4x4 {
    let k = m.vec([0x6170_7865, 0x3320_646e, 0x7962_2d32, 0x6b20_6574]);
    Mach::u32x4x4::from_lanes([k, k, k, k])
}

fn main() {
    let x = refill(Gen);
    println!("{:?}", x);
    let l: [u32; 4] = x.to_lanes()[2].to_lanes();
    println!("{:x?}", l);
}
`
	out, code := buildAndRun(t, "let_hint_assoc_call_array", src, false)
	if want := "X4([U32x4([1634760805, 857760878, 2036477234, 1797285236]), U32x4([1634760805, 857760878, 2036477234, 1797285236]), U32x4([1634760805, 857760878, 2036477234, 1797285236]), U32x4([1634760805, 857760878, 2036477234, 1797285236])])\n[61707865, 3320646e, 79622d32, 6b206574]\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// A buffer sized by `Layout::new::<T>()` / `Layout::array::<T>(n)` holds n
// elements addressed with `ptr.add(i)`, also when T has a zero-sized field
// whose C storage pads the element (hashbrown's RawTable<(i32, ())> behind
// HashSet<i32> corrupted the heap when Layout used rustc's 4-byte size).
func TestBuildLayoutCoversPointerStride(t *testing.T) {
	src := `
use std::alloc::{alloc, dealloc, Layout};

fn fill(n: usize) -> (bool, i64) {
    let one = Layout::new::<(i32, ())>();
    let arr = Layout::array::<(i32, ())>(n).unwrap();
    unsafe {
        let p = alloc(arr) as *mut (i32, ());
        let stride = p.add(1) as usize - p as usize;
        for i in 0..n {
            p.add(i).write((i as i32 * 3, ()));
        }
        let mut sum = 0i64;
        for i in 0..n {
            sum += (*p.add(i)).0 as i64;
        }
        dealloc(p as *mut u8, arr);
        (stride <= one.size() && stride * n <= arr.size(), sum)
    }
}

fn main() {
    for n in [1, 7, 1000] {
        println!("{:?}", fill(n));
    }
}
`
	out, code := buildAndRun(t, "layout_pointer_stride", src, false)
	if want := "(true, 0)\n(true, 63)\n(true, 1498500)\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// std::alloc::System through the GlobalAlloc trait (allocator-api2's
// stable System allocator): alloc, realloc keeping the old bytes,
// alloc_zeroed and dealloc.
func TestBuildGlobalAllocSystem(t *testing.T) {
	src := `
use std::alloc::{GlobalAlloc, Layout, System};

fn main() {
    let lay = Layout::array::<u32>(4).unwrap();
    unsafe {
        let p = System.alloc(lay) as *mut u32;
        for i in 0..4 {
            p.add(i).write(i as u32 * 10);
        }
        let p = System.realloc(p as *mut u8, lay, 32) as *mut u32;
        p.add(7).write(70);
        println!("{} {} {}", *p.add(1), *p.add(3), *p.add(7));
        System.dealloc(p as *mut u8, Layout::array::<u32>(8).unwrap());
        let z = System.alloc_zeroed(Layout::new::<u64>()) as *mut u64;
        println!("{}", *z);
        System.dealloc(z as *mut u8, Layout::new::<u64>());
    }
}
`
	out, code := buildAndRun(t, "global_alloc_system", src, false)
	if want := "10 30 70\n0\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// FFI (interpreter has no foreign calls): a C-variadic extern takes extra
// arguments, CStr::from_ptr reads up to the NUL, and stdout is line-buffered
// like Rust's LineWriter, so println! lines precede a later raw
// `write(1, ..)` into the test's stdout pipe.
func TestBuildFFIVariadicCStrLineBuffered(t *testing.T) {
	src := `use std::ffi::{CStr, CString};
use std::os::raw::{c_char, c_int, c_void};

extern "C" {
    fn snprintf(buf: *mut c_char, n: usize, fmt: *const c_char, ...) -> c_int;
    fn strlen(s: *const c_char) -> usize;
    fn write(fd: c_int, buf: *const c_void, n: usize) -> isize;
}

fn main() {
    let mut buf = [0 as c_char; 64];
    let fmt = CString::new("%d-%s-%ld").unwrap();
    let word = CString::new("mid").unwrap();
    let n = unsafe { snprintf(buf.as_mut_ptr(), buf.len(), fmt.as_ptr(), 7 as c_int, word.as_ptr(), 1_000_000_000_000i64) };
    let s = unsafe { CStr::from_ptr(buf.as_ptr()) };
    println!("{} {:?} {}", n, s.to_str().unwrap(), unsafe { strlen(buf.as_ptr()) });

    println!("before raw write");
    let w = b"raw write\n";
    let r = unsafe { write(1, w.as_ptr() as *const c_void, w.len()) };
    println!("after raw write {}", r);
}
`
	out, code := buildAndRun(t, "ffi_variadic_cstr_order", src, false)
	if want := "19 \"7-mid-1000000000000\" 19\nbefore raw write\nraw write\nafter raw write 10\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// A local typed only by a later use through a trait-bound generic method
// reached by Deref, from a bounded inherent impl (crossbeam-epoch
// Queue::new: `Owned::new(Node { data: MaybeUninit::uninit(), .. })`,
// `.into_shared(g)` from `impl<T: Pointable> Owned<T>`, then
// `head.store(P: Pointer<T>)` through CachePadded's Deref, with the generic
// `impl<T> Pointer<T> for Shared<T>`): the node is allocated at its real size.
// Native only: the interpreter's size_of_val still reports 8 here.
func TestBuildLetTypedThroughBoundedGenericImpl(t *testing.T) {
	src := `use std::marker::PhantomData;
use std::mem::MaybeUninit;

trait Pointer<T: Pointable> {
    fn into_usize(self) -> usize;
}

struct Owned<T> {
    b: Box<T>,
}
struct Shared<T> {
    p: usize,
    _m: PhantomData<*const T>,
}
struct Guard;

impl<T> Owned<T> {
    fn new(v: T) -> Owned<T> {
        Owned { b: Box::new(v) }
    }
}
trait Pointable {}
impl<T> Pointable for T {}
impl<T: Pointable> Owned<T> {
    fn into_shared(self, _g: &Guard) -> Shared<T> {
        Shared { p: Box::into_raw(self.b) as usize, _m: PhantomData }
    }
}
impl<T: Pointable> Pointer<T> for Owned<T> {
    fn into_usize(self) -> usize {
        Box::into_raw(self.b) as usize
    }
}
impl<T: Pointable> Pointer<T> for Shared<T> {
    fn into_usize(self) -> usize {
        self.p
    }
}

struct Atomic<T> {
    p: usize,
    _m: PhantomData<*mut T>,
}
impl<T: Pointable> Atomic<T> {
    fn null() -> Atomic<T> {
        Atomic { p: 0, _m: PhantomData }
    }
    fn store<P: Pointer<T>>(&mut self, p: P) {
        self.p = p.into_usize();
    }
}

struct Node<T> {
    data: MaybeUninit<T>,
    next: Atomic<Node<T>>,
}
struct Queue<T> {
    head: CachePadded<Atomic<Node<T>>>,
}
impl<T> Queue<T> {
    fn new() -> Queue<T> {
        let mut q = Queue { head: CachePadded::new(Atomic::null()) };
        let guard = &Guard;
        let sentinel = Owned::new(Node { data: MaybeUninit::uninit(), next: Atomic::null() });
        println!("sentinel {}", std::mem::size_of_val(&*sentinel.b));
        let sentinel = sentinel.into_shared(guard);
        q.head.store(sentinel);
        q
    }
}

fn main() {
    let q: Queue<[u64; 16]> = Queue::new();
    println!("{}", q.head.p != 0);
}

struct CachePadded<T> { value: T }
impl<T> CachePadded<T> { fn new(t: T) -> CachePadded<T> { CachePadded { value: t } } }
impl<T> std::ops::Deref for CachePadded<T> { type Target = T; fn deref(&self) -> &T { &self.value } }
impl<T> std::ops::DerefMut for CachePadded<T> { fn deref_mut(&mut self) -> &mut T { &mut self.value } }
`
	out, code := buildAndRun(t, "let_typed_through_bound", src, false)
	if want := "sentinel 136\ntrue\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// A generic fn item mapper whose T comes only from a struct field's
// `Map<.., fn(&AnyValue) -> &T>` type (clap's ArgMatches::get_many). The
// interpreter has no std `Map` type to carry that, so this is native-only.
func TestBuildFnItemMapperTypedByStructField(t *testing.T) {
	src := `use std::any::Any;
use std::iter::{Flatten, Map};
use std::slice::Iter;
use std::sync::Arc;

#[derive(Clone)]
struct AnyValue { inner: Arc<dyn Any + Send + Sync + 'static> }

fn unwrap_downcast_ref<T: Any + Clone + Send + Sync + 'static>(value: &AnyValue) -> &T {
    value.inner.downcast_ref::<T>().expect("type")
}

struct ValuesRef<'a, T> { iter: Map<Flatten<Iter<'a, Vec<AnyValue>>>, fn(&AnyValue) -> &T> }

impl<'a, T: 'a> Iterator for ValuesRef<'a, T> {
    type Item = &'a T;
    fn next(&mut self) -> Option<Self::Item> { self.iter.next() }
}

struct Matched { vals: Vec<Vec<AnyValue>> }

impl Matched {
    fn get_many<T: Any + Clone + Send + Sync + 'static>(&self) -> ValuesRef<'_, T> {
        let values = self.vals.iter().flatten();
        ValuesRef { iter: values.map(unwrap_downcast_ref) }
    }
}

fn main() {
    let m = Matched { vals: vec![vec![AnyValue { inner: Arc::new(String::from("a")) }], vec![AnyValue { inner: Arc::new(String::from("b")) }]] };
    let v: Vec<&String> = m.get_many::<String>().collect();
    println!("{:?}", v);
}
`
	out, code := buildAndRun(t, "fn_item_mapper_field", src, false)
	if want := "[\"a\", \"b\"]\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// Option<NonNull<T>> is a bare pointer (rustc's niche layout): tokio-style
// repr(C) cells reach the trailer through a const offset computed from
// size_of/align_of, which must agree with the real C field offsets. An Option
// of a raw pointer keeps Some(null). Native-only: the interpreter does not
// model field addresses by layout.
func TestBuildOptionNonNullNicheLayout(t *testing.T) {
	src := `use std::marker::PhantomData;

#[repr(C)]
struct Header {
    state: usize,
    next: Option<std::ptr::NonNull<Header>>,
    id: Option<std::num::NonZeroU64>,
}

#[repr(C)]
struct Core<T> {
    scheduler: u64,
    stage: Option<T>,
}

#[repr(C)]
struct Trailer {
    owned: usize,
}

#[repr(C)]
struct Cell<T> {
    header: Header,
    core: Core<T>,
    trailer: Trailer,
}

const fn get_trailer_offset(header_size: usize, core_size: usize, core_align: usize, trailer_align: usize) -> usize {
    let mut offset = header_size;
    let core_misalign = offset % core_align;
    if core_misalign > 0 {
        offset += core_align - core_misalign;
    }
    offset += core_size;
    let trailer_misalign = offset % trailer_align;
    if trailer_misalign > 0 {
        offset += trailer_align - trailer_misalign;
    }
    offset
}

struct OffsetHelper<T>(PhantomData<T>);

impl<T> OffsetHelper<T> {
    const TRAILER_OFFSET: usize = get_trailer_offset(
        std::mem::size_of::<Header>(),
        std::mem::size_of::<Core<T>>(),
        std::mem::align_of::<Core<T>>(),
        std::mem::align_of::<Trailer>(),
    );
}

fn trailer<T>(c: &Cell<T>) -> usize {
    let p = c as *const Cell<T> as *const u8;
    let t = unsafe { &*(p.add(OffsetHelper::<T>::TRAILER_OFFSET) as *const Trailer) };
    t.owned
}

fn main() {
    let raw: Option<*mut u8> = Some(std::ptr::null_mut());
    println!("raw some={} null={}", raw.is_some(), raw.map(|p| p.is_null()).unwrap_or(false));
    let a = Cell { header: Header { state: 1, next: None, id: None }, core: Core { scheduler: 2, stage: Some([7u8; 40]) }, trailer: Trailer { owned: 99 } };
    let b = Cell { header: Header { state: 1, next: None, id: None }, core: Core { scheduler: 2, stage: Some(5u16) }, trailer: Trailer { owned: 42 } };
    println!("{} {}", trailer(&a), trailer(&b));
    println!("hdr={} core40={} core16={} al40={} al16={} tr={}", std::mem::size_of::<Header>(), std::mem::size_of::<Core<[u8; 40]>>(), std::mem::size_of::<Core<u16>>(), std::mem::align_of::<Core<[u8; 40]>>(), std::mem::align_of::<Core<u16>>(), std::mem::align_of::<Trailer>());
    println!("off40={} off16={}", OffsetHelper::<[u8; 40]>::TRAILER_OFFSET, OffsetHelper::<u16>::TRAILER_OFFSET);
    println!("real40={} real16={}", (&a.trailer as *const Trailer as usize) - (&a as *const Cell<[u8; 40]> as usize), (&b.trailer as *const Trailer as usize) - (&b as *const Cell<u16> as usize));
}
`
	out, code := buildAndRun(t, "option_nonnull_niche", src, false)
	if want := "raw some=true null=true\n99 42\nhdr=24 core40=56 core16=16 al40=8 al16=8 tr=8\noff40=80 off16=40\nreal40=80 real16=40\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// winnow's `digit1.parse_to::<u32>()`: a provided trait method called on a
// generic fn item through the blanket `impl<F: FnMut(&mut I) -> Result<O, E>>
// Parser<I, O, E> for F` ties the fn's Input to the parser's I, and a method
// on an opaque `impl Parser<I, (O, O), E>` return types through the trait.
// Native-only: the interpreter does not yet type E through PhantomData.
func TestBuildFnItemReceiverThroughFnBlanket(t *testing.T) {
	src := `use std::marker::PhantomData;
use std::str::FromStr;

trait Stream {
    type Slice;
    fn take_digits(&mut self) -> Self::Slice;
}

impl<'a> Stream for &'a str {
    type Slice = &'a str;
    fn take_digits(&mut self) -> &'a str {
        let n = self.find(|c: char| !c.is_ascii_digit()).unwrap_or(self.len());
        let (a, b) = self.split_at(n);
        *self = b;
        a
    }
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn parse_to<O2>(self) -> ParseTo<Self, I, O, O2, E>
    where
        Self: Sized,
    {
        ParseTo { p: self, _m: PhantomData }
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E> {
        self(input)
    }
}

struct ParseTo<P, I, O, O2, E> {
    p: P,
    _m: PhantomData<(I, O, O2, E)>,
}

impl<P, I, O, O2, E> Parser<I, O2, E> for ParseTo<P, I, O, O2, E>
where
    P: Parser<I, O, E>,
    O: AsRef<str>,
    O2: FromStr,
    E: From<String>,
{
    fn parse_next(&mut self, input: &mut I) -> Result<O2, E> {
        let o = self.p.parse_next(input)?;
        o.as_ref().parse::<O2>().map_err(|_| E::from("bad".to_string()))
    }
}

fn digit1<Input: Stream, Error>(input: &mut Input) -> Result<<Input as Stream>::Slice, Error> {
    Ok(input.take_digits())
}

fn twice<I, O, E>(mut p: impl Parser<I, O, E>) -> impl Parser<I, (O, O), E> {
    move |i: &mut I| {
        let a = p.parse_next(i)?;
        let b = p.parse_next(i)?;
        Ok((a, b))
    }
}

fn num(s: &mut &str) -> Result<u32, String> {
    digit1.parse_to::<u32>().parse_next(s)
}

fn pair(s: &mut &str) -> Result<(u32, u32), String> {
    twice(digit1.parse_to::<u32>()).parse_next(s)
}

fn main() {
    let mut s = "123abc";
    println!("{:?} {:?}", num(&mut s), s);
    let mut t = "4";
    println!("{:?}", pair(&mut t));
}
`
	out, code := buildAndRun(t, "fn_item_fn_blanket", src, false)
	if want := "Ok(123) \"abc\"\nErr(\"bad\")\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `(self.by_ref(), eof).parse_next(..)` in a trait's provided method (winnow's
// `Parser::parse`): Self's provided `by_ref` and the scope bound `Self: Parser<I,
// O, E>` type the tuple impl, so `eof`'s E is the caller's error type.
func TestBuildProvidedMethodOnSelfInTraitBody(t *testing.T) {
	src := `#[derive(Debug, PartialEq)]
struct CtxError(&'static str);

trait ParserError<I>: Sized {
    fn from_input(input: &I) -> Self;
}

impl<I> ParserError<I> for CtxError {
    fn from_input(_: &I) -> Self {
        CtxError("eof expected")
    }
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn by_ref(&mut self) -> ByRef<'_, Self>
    where
        Self: Sized,
    {
        ByRef { p: self }
    }
    fn parse(&mut self, mut input: I) -> Result<O, E>
    where
        Self: Sized,
        I: Stream,
        E: ParserError<I>,
    {
        let (o, _) = (self.by_ref(), eof).parse_next(&mut input)?;
        Ok(o)
    }
}

struct ByRef<'p, P> {
    p: &'p mut P,
}

impl<I, O, E, P: Parser<I, O, E>> Parser<I, O, E> for ByRef<'_, P> {
    fn parse_next(&mut self, i: &mut I) -> Result<O, E> {
        self.p.parse_next(i)
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, i: &mut I) -> Result<O, E> {
        self(i)
    }
}

impl<I, O1, O2, E, P1: Parser<I, O1, E>, P2: Parser<I, O2, E>> Parser<I, (O1, O2), E> for (P1, P2) {
    fn parse_next(&mut self, i: &mut I) -> Result<(O1, O2), E> {
        let a = self.0.parse_next(i)?;
        let b = self.1.parse_next(i)?;
        Ok((a, b))
    }
}

trait Stream: Copy {
    fn empty(&self) -> bool;
}

impl Stream for &str {
    fn empty(&self) -> bool {
        self.is_empty()
    }
}

fn eof<I: Stream, E: ParserError<I>>(input: &mut I) -> Result<I, E> {
    if input.empty() {
        Ok(*input)
    } else {
        Err(E::from_input(input))
    }
}

fn num(s: &mut &'static str) -> Result<u32, CtxError> {
    let n = s.len() - s.trim_start_matches(|c: char| c.is_ascii_digit()).len();
    let (d, rest) = s.split_at(n);
    *s = rest;
    d.parse().map_err(|_| CtxError("digits"))
}

fn main() {
    println!("{:?}", num.parse("42"));
    println!("{:?}", num.parse("4x"));
}
`
	out, code := buildAndRun(t, "testbuildprovidedmethodonselfintraitbody", src, false)
	if want := "Ok(42)\nErr(CtxError(\"eof expected\"))\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `S: Parser<I, O2, E>` with S = char (winnow's separated): O2 is fixed only by
// the impl `Parser<I, char, E> for char`, whose I and E stay open.
func TestBuildImplArgFixedByBoundOnly(t *testing.T) {
	src := `#[derive(Debug)]
struct Ctx(u32);

trait PErr<I>: Sized {
    fn mk(i: &I) -> Self;
}

impl<I> PErr<I> for Ctx {
    fn mk(_: &I) -> Self {
        Ctx(7)
    }
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
}

fn lit<E: PErr<&'static str>>(c: char, i: &mut &'static str) -> Result<char, E> {
    if i.starts_with(c) {
        *i = &i[c.len_utf8()..];
        Ok(c)
    } else {
        Err(E::mk(i))
    }
}

trait Stream {
    fn eat(&mut self, c: char) -> bool;
}

impl Stream for &'static str {
    fn eat(&mut self, c: char) -> bool {
        if self.starts_with(c) {
            *self = &self[c.len_utf8()..];
            true
        } else {
            false
        }
    }
}

fn lit2<I: Stream, E: PErr<I>>(c: char, i: &mut I) -> Result<char, E> {
    if i.eat(c) { Ok(c) } else { Err(E::mk(i)) }
}

impl<I, E> Parser<I, char, E> for char
where
    I: Stream,
    E: PErr<I>,
{
    fn parse_next(&mut self, i: &mut I) -> Result<char, E> {
        lit2(*self, i)
    }
}

fn twice_<I, O, E, P: Parser<I, O, E>>(p: &mut P, i: &mut I) -> Result<(O, O), E> {
    let a = match p.parse_next(i) {
        Err(e) => return Err(e),
        Ok(o) => o,
    };
    match p.parse_next(i) {
        Err(e) => Err(e),
        Ok(b) => Ok((a, b)),
    }
}

fn sep_<I, O, O2, E, P: Parser<I, O, E>, S: Parser<I, O2, E>>(p: &mut P, s: &mut S, i: &mut I) -> Result<(O, O), E> {
    let a = match p.parse_next(i) {
        Err(e) => return Err(e),
        Ok(o) => o,
    };
    match s.parse_next(i) {
        Err(e) => return Err(e),
        Ok(_) => {}
    }
    match p.parse_next(i) {
        Err(e) => Err(e),
        Ok(b) => Ok((a, b)),
    }
}

fn twice<I, O, E, P: Parser<I, O, E>>(mut p: P, i: &mut I) -> Result<(O, O), E> {
    twice_(&mut p, i)
}

fn sep<I, O, O2, E, P: Parser<I, O, E>, S: Parser<I, O2, E>>(mut p: P, mut s: S, i: &mut I) -> Result<(O, O), E> {
    sep_(&mut p, &mut s, i)
}

fn main() {
    let mut s = "a,ab";
    let r: Result<(char, char), Ctx> = sep('a', ',', &mut s);
    println!("{:?} {:?}", r, s);
    let r: Result<(char, char), Ctx> = sep('a', ',', &mut s);
    println!("{:?} {:?}", r, s);
    let mut s = "aab";
    let r: Result<(char, char), Ctx> = twice('a', &mut s);
    println!("{:?} {:?}", r, s);
    let r: Result<(char, char), Ctx> = twice('a', &mut s);
    println!("{:?} {:?}", r, s);
}
`
	out, code := buildAndRun(t, "testbuildimplargfixedbyboundonly", src, false)
	if want := "Ok(('a', 'a')) \"b\"\nErr(Ctx(7)) \"b\"\nOk(('a', 'a')) \"b\"\nErr(Ctx(7)) \"b\"\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `any.map(AsChar::as_char).parse_next(input)?` in a fn returning `Result<_, E>`
// (E a parameter): the `?` conversion's only candidate `From<T> for T` makes the
// fn item's error E.
func TestBuildFnItemMapErrorFromTry(t *testing.T) {
	src := `trait Stream {
    type Token;
    fn next_token(&mut self) -> Option<Self::Token>;
}

impl<'a> Stream for &'a str {
    type Token = char;
    fn next_token(&mut self) -> Option<char> {
        let c = self.chars().next()?;
        *self = &self[c.len_utf8()..];
        Some(c)
    }
}

trait PErr<I>: Sized {
    fn from_input(i: &I) -> Self;
}

#[derive(Debug)]
struct Ctx;

impl<I> PErr<I> for Ctx {
    fn from_input(_: &I) -> Self {
        Ctx
    }
}

trait AsChar {
    fn as_char(self) -> char;
}

impl AsChar for char {
    fn as_char(self) -> char {
        self
    }
}

struct Map<P, G, O> {
    p: P,
    g: G,
    o: std::marker::PhantomData<O>,
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn map<G, O2>(self, g: G) -> Map<Self, G, O>
    where
        G: FnMut(O) -> O2,
        Self: Sized,
    {
        Map { p: self, g, o: std::marker::PhantomData }
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, i: &mut I) -> Result<O, E> {
        self(i)
    }
}

impl<I, O, O2, E, P: Parser<I, O, E>, G: FnMut(O) -> O2> Parser<I, O2, E> for Map<P, G, O> {
    fn parse_next(&mut self, i: &mut I) -> Result<O2, E> {
        self.p.parse_next(i).map(&mut self.g)
    }
}

fn any<I: Stream, E: PErr<I>>(input: &mut I) -> Result<I::Token, E> {
    match input.next_token() {
        Some(t) => Ok(t),
        None => Err(E::from_input(input)),
    }
}

fn sign<I: Stream, E: PErr<I>>(input: &mut I) -> Result<bool, E>
where
    I::Token: AsChar,
{
    let c = any.map(AsChar::as_char).parse_next(input)?;
    Ok(c == '-')
}

fn main() {
    let mut s = "-1";
    let r: Result<bool, Ctx> = sign(&mut s);
    println!("{:?} {:?}", r, s);
    let mut e = "";
    let r: Result<bool, Ctx> = sign(&mut e);
    println!("{:?}", r);
}
`
	out, code := buildAndRun(t, "testbuildfnitemmaperrorfromtry", src, false)
	if want := "Ok(true) \"1\"\nErr(Ctx)\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// A closure `move |i: &mut _|` (winnow's dispatch!) passed through `impl Parser`:
// its parameter takes the checker's type, and the `?` error the closure's.
func TestBuildClosureInferHoleParam(t *testing.T) {
	src := `trait Stream {
    type Token;
    fn next_token(&mut self) -> Option<Self::Token>;
}

impl<'a> Stream for &'a str {
    type Token = char;
    fn next_token(&mut self) -> Option<char> {
        let c = self.chars().next()?;
        *self = &self[c.len_utf8()..];
        Some(c)
    }
}

trait PErr<I>: Sized {
    fn from_input(i: &I) -> Self;
}

#[derive(Debug)]
struct Ctx;

impl<I> PErr<I> for Ctx {
    fn from_input(_: &I) -> Self {
        Ctx
    }
}

trait AsChar {
    fn as_char(self) -> char;
}

impl AsChar for char {
    fn as_char(self) -> char {
        self
    }
}

struct Map<P, G, O> {
    p: P,
    g: G,
    o: std::marker::PhantomData<O>,
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn map<G, O2>(self, g: G) -> Map<Self, G, O>
    where
        G: FnMut(O) -> O2,
        Self: Sized,
    {
        Map { p: self, g, o: std::marker::PhantomData }
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, i: &mut I) -> Result<O, E> {
        self(i)
    }
}

impl<I, O, O2, E, P: Parser<I, O, E>, G: FnMut(O) -> O2> Parser<I, O2, E> for Map<P, G, O> {
    fn parse_next(&mut self, i: &mut I) -> Result<O2, E> {
        self.p.parse_next(i).map(&mut self.g)
    }
}

fn any<I: Stream, E: PErr<I>>(input: &mut I) -> Result<I::Token, E> {
    match input.next_token() {
        Some(t) => Ok(t),
        None => Err(E::from_input(input)),
    }
}

fn trace<I, O, E>(_name: &str, mut p: impl Parser<I, O, E>) -> impl Parser<I, O, E> {
    move |i: &mut I| p.parse_next(i)
}

fn sign<I: Stream, E: PErr<I>>(input: &mut I) -> Result<bool, E>
where
    I::Token: AsChar,
{
    trace("dispatch", move |i: &mut _| {
        let initial = any.map(AsChar::as_char).parse_next(i)?;
        match initial {
            '-' => Ok(true),
            _ => Ok(false),
        }
    })
    .parse_next(input)
}

fn main() {
    let mut s = "-1";
    let r: Result<bool, Ctx> = sign(&mut s);
    println!("{:?} {:?}", r, s);
    let mut e = "";
    let r: Result<bool, Ctx> = sign(&mut e);
    println!("{:?}", r);
}
`
	out, code := buildAndRun(t, "testbuildclosureinferholeparam", src, false)
	if want := "Ok(true) \"1\"\nErr(Ctx)\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `self.0.parse_next(i)` in `impl<.., A: Parser<I, O, E>, ..> Alt<I, O, E> for (A,
// B)` (winnow's alt): the element's bound gives the char impl's open E.
func TestBuildTupleSelfFieldBounds(t *testing.T) {
	src := `#[derive(Debug)]
struct Ctx(u32);

trait PErr<I>: Sized {
    fn mk(i: &I) -> Self;
}

impl<I> PErr<I> for Ctx {
    fn mk(_: &I) -> Self {
        Ctx(7)
    }
}

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
}

fn lit<E: PErr<&'static str>>(c: char, i: &mut &'static str) -> Result<char, E> {
    if i.starts_with(c) {
        *i = &i[c.len_utf8()..];
        Ok(c)
    } else {
        Err(E::mk(i))
    }
}

trait Stream {
    fn eat(&mut self, c: char) -> bool;
}

impl Stream for &'static str {
    fn eat(&mut self, c: char) -> bool {
        if self.starts_with(c) {
            *self = &self[c.len_utf8()..];
            true
        } else {
            false
        }
    }
}

fn lit2<I: Stream, E: PErr<I>>(c: char, i: &mut I) -> Result<char, E> {
    if i.eat(c) { Ok(c) } else { Err(E::mk(i)) }
}

impl<I, E> Parser<I, char, E> for char
where
    I: Stream,
    E: PErr<I>,
{
    fn parse_next(&mut self, i: &mut I) -> Result<char, E> {
        lit2(*self, i)
    }
}

trait Alt<I, O, E> {
    fn choice(&mut self, i: &mut I) -> Result<O, E>;
}

impl<I, O, E, A: Parser<I, O, E>, B: Parser<I, O, E>> Alt<I, O, E> for (A, B) {
    fn choice(&mut self, i: &mut I) -> Result<O, E> {
        match self.0.parse_next(i) {
            Err(_) => {}
            res => return res,
        }
        match self.1.parse_next(i) {
            Err(e) => Err(e),
            res => res,
        }
    }
}

fn alt<I, O, E, T: Alt<I, O, E>>(mut t: T, i: &mut I) -> Result<O, E> {
    t.choice(i)
}

fn twice<I, O, E, P: Parser<I, O, E>>(mut p: P, i: &mut I) -> Result<(O, O), E> {
    let a = p.parse_next(i)?;
    let b = p.parse_next(i)?;
    Ok((a, b))
}

fn main() {
    let mut s = "ba";
    let r: Result<char, Ctx> = alt(('a', 'b'), &mut s);
    println!("{:?} {:?}", r, s);
    let r: Result<char, Ctx> = alt(('a', 'b'), &mut s);
    println!("{:?} {:?}", r, s);
    let r: Result<char, Ctx> = alt(('x', 'y'), &mut s);
    println!("{:?} {:?}", r, s);
    let mut s = "aab";
    let r: Result<(char, char), Ctx> = twice('a', &mut s);
    println!("{:?} {:?}", r, s);
    let r: Result<(char, char), Ctx> = twice('a', &mut s);
    println!("{:?} {:?}", r, s);
}
`
	out, code := buildAndRun(t, "testbuildtupleselffieldbounds", src, false)
	if want := "Ok('b') \"a\"\nOk('a') \"\"\nErr(Ctx(7)) \"\"\nOk(('a', 'a')) \"b\"\nErr(Ctx(7)) \"b\"\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}

// `cut(".".void())`: the argument position `P: Parser<I, O, E>` hints a fn
// pointer (the trait's `FnMut` blanket impl), but a provided generic-trait
// method's struct result is typed by the checker (winnow's `cut_err`), so
// the closure inside cut sees E = Ctx, which only the later
// `.parse_next(i)` against the fn's return type fixes. The interpreter does
// not yet resolve `E::from` there, so this is native-only.
func TestBuildProvidedMethodUnderFnPtrHint(t *testing.T) {
	src := `use std::marker::PhantomData;

#[derive(Debug)]
struct Ctx(u32);

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn void(self) -> Void<Self, I, O, E>
    where
        Self: Sized,
    {
        Void { p: self, m: PhantomData }
    }
}

struct Void<P, I, O, E> {
    p: P,
    m: PhantomData<(I, O, E)>,
}

impl<P: Parser<I, O, E>, I, O, E> Parser<I, (), E> for Void<P, I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<(), E> {
        self.p.parse_next(input).map(|_| ())
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E> {
        self(input)
    }
}

trait Wrap {
    fn wrap(self) -> Self;
}

impl Wrap for Ctx {
    fn wrap(self) -> Self {
        Ctx(self.0 + 100)
    }
}

impl<'s, E: From<u32>> Parser<&'s str, &'s str, E> for &'static str {
    fn parse_next(&mut self, input: &mut &'s str) -> Result<&'s str, E> {
        if input.starts_with(*self) {
            let (a, b) = input.split_at(self.len());
            *input = b;
            Ok(a)
        } else {
            Err(E::from(input.len() as u32))
        }
    }
}

impl From<u32> for Ctx {
    fn from(n: u32) -> Self {
        Ctx(n)
    }
}

fn cut<I, O, E: Wrap, P: Parser<I, O, E>>(mut p: P) -> impl Parser<I, O, E> {
    move |i: &mut I| p.parse_next(i).map_err(|e| e.wrap())
}

fn d(i: &mut &str) -> Result<(), Ctx> {
    cut(".".void()).parse_next(i)
}

fn main() {
    let mut s = ".x";
    println!("{:?} {:?}", d(&mut s), s);
    let mut t = "abc";
    println!("{:?} {:?}", d(&mut t), t);
}
`
	out, code := buildAndRun(t, "provided_method_fnptr_hint", src, false)
	if want := "Ok(()) \"x\"\nErr(Ctx(103)) \"abc\"\n"; code != 0 || out != want {
		t.Fatalf("code %d, got %q, want %q", code, out, want)
	}
}
