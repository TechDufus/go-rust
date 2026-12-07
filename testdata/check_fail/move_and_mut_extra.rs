// E0507 and E0596 extra borrow/move/mutability checks: nested ref patterns,
// ref mut behind shared refs, ref mut binding immutability, match guard moves
// and mut borrows, raw pointer moves and &raw mut mutability, overloaded
// Deref/DerefMut/Pin/Index/AddAssign, static &mut, atomics, repr(packed)
// derives, iterator closure param hints, Fn closures, and implicit reborrows.
#![allow(dead_code, unused_variables, unused_mut, unused_assignments)]

use std::cell::RefCell;
use std::marker::PhantomPinned;
use std::ops::{AddAssign, Deref, DerefMut, Index};
use std::pin::Pin;
use std::rc::Rc;
use std::sync::atomic::AtomicBool;

struct U;
struct A;
impl A {
    fn at_mut(&mut self) {}
    fn at_ref(&self) {}
    fn consume(self) {}
}

enum E {
    Empty,
    Str(String),
    Num(i32),
}

struct Wrap<T>(T);
impl<T> Deref for Wrap<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.0
    }
}
impl<T> DerefMut for Wrap<T> {
    fn deref_mut(&mut self) -> &mut T {
        &mut self.0
    }
}

struct ReadOnlyWrap<T>(T);
impl<T> Deref for ReadOnlyWrap<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.0
    }
}

struct HasField {
    field: Option<U>,
}

struct Bar {
    field: Vec<i32>,
}

struct RoIndex(A);
impl Index<usize> for RoIndex {
    type Output = A;
    fn index(&self, _: usize) -> &A {
        &self.0
    }
}

struct Int(i32);
impl AddAssign for Int {
    fn add_assign(&mut self, _: Int) {}
}

struct MyPin(PhantomPinned);
impl MyPin {
    fn at_mut(&mut self) {}
    fn at_ref(&self) {}
}

#[repr(packed)]
#[derive(PartialEq)]
struct PackedBad(u8, String);

#[repr(packed)]
#[derive(PartialEq)]
struct PackedOk(u8, u32);

fn take_mut_str(_: &mut String) {}
fn take_mut_i32(_: &mut i32) {}
fn take_mut_unit(_: &mut ()) {}
fn call_fn<F: Fn()>(f: F) {
    f();
}

// 1. Nested ref patterns (E0507)
fn pat_nested_ref(x: &Option<Box<i32>>, e: &E, a: &Option<String>, b: &Option<String>) {
    match x {
        &Some(_y) => (),
        &None => (),
    }
    if let &E::Str(_s) = e {}
    match (a, b) {
        (None, &c) => { let _ = c; }
        _ => {}
    }
}

// 2. mut binding under default binding mode (E0507)
fn pat_mut_default_mode() {
    let p = (U, U);
    let (_a, mut _b) = &p;
    let mut pm = (U, U);
    let (_c, mut _d) = &mut pm;
}

// 3. ref mut behind shared ref (E0596)
fn pat_ref_mut_shared(&ref mut _s: &[i32], sl: &[i32]) {
    for &ref mut _x in sl {}
    let arr = vec![E::Num(0)];
    if let (Some(E::Num(ref mut val)), _) = (&arr.get(0), 0) {
        *val = 1;
    }
}

// 4. ref mut binding itself is immutable (E0596)
fn ref_mut_binding_immut() {
    let mut v = vec![String::new()];
    let ref mut key = v[0];
    take_mut_str(&mut key);
}

// 5. Match guard moves & mutable borrows (E0507 & E0596)
fn match_guard_checks() {
    match Some(&4) {
        ref mut foo if { let _bar = foo; false } => {}
        _ => {}
    }
    let mut b = &mut true;
    match b {
        ref mut r if { let _bar = &mut *r; false } => { let _ = &mut *r; }
        _ => {}
    }
}

// 6. Raw pointer move (E0507) & &raw mut mutability (E0596)
unsafe fn raw_ptr_checks(p: *const Box<i32>) -> Box<i32> {
    let x = &0;
    let _q1 = &raw mut *x;
    let cp = &0 as *const i32;
    let _q2 = &raw mut *cp;
    *p
}

// 7. Overloaded Deref/DerefMut, Pin, Rc, RefCell, Index, AddAssign
fn deref_and_index_checks(
    wrap: Wrap<HasField>,
    own1: Wrap<i32>,
    own2: Wrap<i32>,
    ro: ReadOnlyWrap<A>,
    c: RoIndex,
    mut pin_ref: Pin<&A>,
    mut pin_non_unpin: Pin<&mut MyPin>,
) {
    if let Some(mut _v) = wrap.field {}
    let _ = &mut *own1;
    *own2 = 3;
    let _ = ro;
    let rc = Rc::new(Bar { field: vec![] });
    drop(rc.field);
    let cell = RefCell::new(A);
    cell.borrow().consume();
    let _ = Wrap(vec![1, 2]).into_iter();
    c[0].at_mut();
    pin_ref.at_mut();
    pin_non_unpin.at_mut();
    let v = vec![1, 2, 3];
    v[0] = 4;
    let y = Int(1);
    y += Int(2);
    let b: Box<_> = Box::new(A);
    b.at_mut();
}

// 8. Static containing &mut (E0596) & Atomics non-Copy (E0507)
static TAB: [&mut [u8]; 0] = [];
fn static_and_atomics() {
    let _ = TAB[0].iter_mut();
    let a = AtomicBool::new(false);
    let _a = *&a;
}

// 9. Iterator hints, Fn closures, implicit reborrows, ed2021 closure assign
fn closure_and_iter_checks(
    layers: Vec<A>,
    strs: Vec<String>,
    pair: &((), &mut ()),
    r: &mut i32,
    cb: &mut Option<&mut dyn FnMut()>,
) {
    let _ = layers.iter().fold(0, |acc, mut layer| {
        layer.at_mut();
        acc
    });
    let _ = strs.iter().enumerate().find(|(_, &s)| s.is_empty());
    let mut x = A;
    call_fn(|| x.at_mut());
    let tup = (vec![1], vec![2]);
    call_fn(|| drop(tup.0));
    take_mut_unit(pair.1);
    let bar = || {
        take_mut_i32(r);
    };
    bar();
    cb.as_ref().map(|c| c());
    let s = String::new();
    let sr = &s;
    let c2 = || {
        *sr = String::new();
    };
    c2();
}

// Valid look-alikes (must produce NO errors)
fn valid_lookalikes(
    x: &Option<Box<i32>>,
    mut own: Wrap<i32>,
    mut pin_ok: Pin<&mut A>,
    mut pin_non_unpin: Pin<&mut MyPin>,
    r: &mut i32,
) {
    match x {
        &Some(ref _y) => (),
        &None => (),
    }
    let p = (U, U);
    let (_a, _b) = &p;
    let q = (1i32, 2i32);
    let (_c, mut _d) = &q;
    let mut v = vec![String::new()];
    let ref mut key = v[0];
    take_mut_str(key);
    match Some(&4) {
        ref mut foo if foo.is_some() => { let _ = foo.take(); }
        _ => {}
    }
    unsafe {
        let n = 42i32;
        let cp: *const i32 = &n;
        let _copy = *cp;
        let mut m = 0i32;
        let mp = &mut m as *mut i32;
        let _rm = &raw mut *mp;
    }
    let _ = &mut *own;
    *own = 5;
    pin_ok.at_mut();
    pin_non_unpin.at_ref();
    let mut bar = || {
        take_mut_i32(r);
    };
    bar();
}

struct WithGetMut(i32);
impl WithGetMut {
    fn get_mut(&mut self) -> &mut i32 {
        &mut self.0
    }
}
fn ok_pin_get_mut_and_file_ref(p: Pin<&mut WithGetMut>, f: &std::fs::File) {
    use std::io::Write;
    let _ = p.get_mut();
    let _ = (&*f).write(&[0]);
    let mut w = f;
    let _ = w.write_all(&[0]);
}
fn ok_reborrow_inner_shared<'a>(lits: &mut &'a [u8]) -> &'a u8 {
    let next = &lits[0];
    *lits = &lits[1..];
    next
}
fn ok_match_empty_slice_and_vec(v: &Option<Vec<i32>>) -> &[i32] {
    match *v {
        None => &[],
        Some(ref xs) => xs,
    }
}

fn main() {}
