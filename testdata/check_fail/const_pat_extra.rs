#![allow(unused, non_upper_case_globals)]
use std::cell::{Cell, UnsafeCell};
use std::ops::Deref;
use std::pin::Pin;
use std::sync::atomic::AtomicUsize;

// --- E0379: const fn in trait and trait impl ---
trait ConstTrait {
    const fn tr_method() -> u32;
}
struct ConstImpl;
impl ConstTrait for ConstImpl {
    const fn tr_method() -> u32 { 0 }
}

// --- E0805: malformed attribute / cfg! arg count ---
#[inline()]
fn bad_inline_empty() {}
#[inline(always, never)]
fn bad_inline_two() {}
#[cfg()]
fn bad_cfg_empty() {}
#[cfg(unix, windows)]
fn bad_cfg_two() {}
fn bad_cfg_macro() {
    if cfg!(not()) {}
}

// --- E0529: expected array or slice ---
fn bad_slice_pat(v: Vec<i32>, o: Option<Vec<i32>>) {
    let [a, b] = v else { return; };
    match o {
        Some([x, y]) => { let _ = (a, b, x, y); }
        _ => {}
    }
}

// --- E0070 & E0067: invalid LHS of assignment / compound assignment ---
const C_IMM: i32 = 1;
fn bad_assigns() {
    1 = 2;
    1 += 2;
    C_IMM = 3;
}

// --- E0164 & E0532: non-tuple constructors in tuple patterns ---
struct Braced { x: i32 }
impl Braced {
    const K: u8 = 1;
    fn make() -> Self { Braced { x: 0 } }
}
enum KindEnum {
    StructVar { a: i32 },
}
fn bad_tuple_pats(b: Braced, e: KindEnum) {
    use KindEnum::StructVar;
    match b {
        Braced::make() => {}
        Braced::K(_) => {}
        _ => {}
    }
    match e {
        StructVar(_) => {}
        KindEnum::StructVar(_) => {}
    }
}

// --- E0720: recursive opaque impl Trait ---
trait OpaqueTr {}
struct Wrap1<T>(T);
struct Wrap2<T>(T);
impl<T> OpaqueTr for Wrap1<T> {}
impl<T> OpaqueTr for Wrap2<T> {}
fn rec_a() -> impl OpaqueTr { Wrap1(rec_b()) }
fn rec_b() -> impl OpaqueTr { Wrap2(rec_a()) }

// --- E0133: extra unsafe operations ---
struct HasUnsafe;
impl HasUnsafe {
    unsafe fn danger(&self) {}
}
unsafe fn danger_free() {}
static mut MUT_PTR: *mut u8 = std::ptr::null_mut();
static mut BAD_DEREF_PTR: *mut u8 = std::ptr::addr_of_mut!(*MUT_PTR);
fn bad_unsafe() {
    HasUnsafe.danger();
    let f = danger_free;
    f();
    let _: unsafe fn() = || { Pin::new_unchecked(&0u8); };
}

// --- E0510: mutation in match guard & slice index invalidation ---
fn bad_guard(mut q: bool) {
    match q {
        false if { q = true; true } => {}
        _ => {}
    }
}
fn bad_slice_index_mut<'a>(mut x: &'a [&'a [i32]], y: &'a [&'a [i32]]) -> i32 {
    x[1][{ x = y; 2 }]
}

// --- E0508: cannot move out of non-copy array ---
struct NonCopy;
fn bad_array_move(a: [NonCopy; 2]) -> NonCopy {
    a[0]
}
fn bad_array_ref_pat(a: &[NonCopy; 2]) -> NonCopy {
    let [_, e] = *a;
    e
}

// --- E0004 & E0005: exhaustiveness & refutability ---
#[derive(Copy, Clone, PartialEq, Eq)]
struct Tag(u8);
impl Tag {
    const ONE: Tag = Tag(1);
}
enum Void {}
enum Two { One, Two }
fn bad_exhaust(t: Tag, p: Pin<Void>) {
    match t {
        Tag::ONE => {}
    }
    match p {}
    match Some(1) {
        Some(1) => {}
        Some(_) => {}
    }
}
fn bad_destruct_assign() {
    Two::One = Two::One;
}
fn bad_refutable(r: &Result<u32, !>) {
    let Ok(_) = r;
    for &1 in [1].iter() {}
    let _ = |3: isize| {};
}

// --- E0015: non-const operations in const / static / const fn ---
const BAD_CLOSURE_CONST: usize = (|| 1usize)();
const BAD_FOR_CONST: () = {
    for _ in 0..3 {}
};
const fn bad_fmt_const() {
    panic!("{:?}", 0);
}
struct DerefSrc;
struct DerefDst;
impl Deref for DerefSrc {
    type Target = DerefDst;
    fn deref(&self) -> &DerefDst {
        static D: DerefDst = DerefDst;
        &D
    }
}
static BAD_DEREF_STATIC: &'static DerefDst = &DerefSrc;

// --- E0493: destructor in const / static / const fn ---
struct WithDrop;
impl Drop for WithDrop {
    fn drop(&mut self) {}
}
const BAD_DROP_TUPLE: i32 = (WithDrop, 0).1;
const fn bad_drop_param<T>(_: Box<T>) {}

// --- E0492: interior mutable shared borrow in const / static ---
const ATOM: AtomicUsize = AtomicUsize::new(0);
const BAD_IM_CONST: &'static AtomicUsize = &ATOM;
const BAD_IM_CELL: &'static Cell<i32> = &Cell::new(1);

// --- E0525: closure kind mismatches ---
fn req_fn(_: impl Fn()) {}
fn bad_closure_kind() {
    let mut v = 0;
    let mut f = || { v += 1; };
    req_fn(&mut f);
}
fn bad_box_fn() -> Box<dyn Fn() -> Vec<u8>> {
    let v = vec![1u8];
    let c = move || v;
    Box::new(c)
}

// --- E0803: lifetime parameter inference in supertrait & projection ---
trait Sup<'x> {}
trait Sub<'x, 'y>: Sup<'x> {}
struct LtS<'a, 'b>(&'a u8, &'b u8);
impl<'a, 'b> Sup<'b> for LtS<'a, 'b> {}
impl<'a, 'b> Sub<'a, 'b> for LtS<'a, 'b> {}

trait Proj<'a, 'b> { type Item; }
impl<'a, 'b> Proj<'a, 'b> for () where 'a: 'b { type Item = (); }
fn bad_proj<'a, 'b>() where <() as Proj<'a, 'b>>::Item: Eq {}

// ===========================================================================
// VALID LOOK-ALIKES (must remain accepted with ZERO errors!)
// ===========================================================================

// Inherent const fn is allowed.
impl ConstImpl {
    const fn ok_inherent() -> u32 { 42 }
}

// Valid attributes and cfg!.
#[inline(always)]
fn ok_inline() {}
#[cfg(not(target_os = "nonexistent"))]
fn ok_cfg() {}

// Valid destructuring assignment including `(..)` and temporary field place.
fn ok_assigns() {
    let (mut a, mut b) = (0, 0);
    (a, b) = (1, 2);
    (..) = (3, 4);
    let mut s = Braced { x: 1 };
    s.x += 2;
    Braced { x: 1 }.x = 3;
}

// Valid recursive RPIT with base case and same type args.
fn ok_rec_rpit(n: u32) -> impl core::fmt::Debug {
    if n == 0 {
        return 0u32;
    }
    ok_rec_rpit(n - 1)
}

// Valid safe addr_of_mut! on static mut (no deref).
static mut OK_BYTE: u8 = 0;
static mut OK_ADDR: *mut u8 = std::ptr::addr_of_mut!(OK_BYTE);

// Valid match guard mutations (uninspected wildcard, or unconditionally diverging).
fn ok_guards(mut q: i32, mut x: Option<u8>) {
    match q {
        _ if { q = 1; false } => {}
        _ => {}
    }
    match x {
        Some(_) if { x = None; return } => {}
        _ => {}
    }
}

// Valid array indexing on Copy element.
fn ok_copy_array(a: [u32; 2]) -> u32 {
    a[0]
}

// Valid const eval: returning Drop local, forgetting generic, Copy bound, Option::None, static borrow, plain panic!.
trait CopySub: Copy {}
const OK_DROP_RET: WithDrop = { let x = WithDrop; x };
const fn ok_const_forget<T>(x: T) { core::mem::forget(x); }
const fn ok_const_copy<T: CopySub>(_: T) {}
const OK_NONE_IM: &'static Option<AtomicUsize> = &None;
static OK_STATIC_ATOM: AtomicUsize = AtomicUsize::new(0);
static OK_STATIC_REF: &'static AtomicUsize = &OK_STATIC_ATOM;
const OK_LOCAL_CELL: () = unsafe {
    let x = UnsafeCell::new(0);
    let p = &x as *const _ as *mut i32;
    *p = 1;
};
const fn ok_const_panic() { panic!("plain message"); }

// Valid projection with required outlives bound.
fn ok_proj<'a: 'b, 'b>() where <() as Proj<'a, 'b>>::Item: Eq {}

fn main() {}
