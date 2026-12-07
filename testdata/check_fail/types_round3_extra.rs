// Pinned compile-fail tests for Wave 7 Worker B (types_round3_extra.go):
// E0620, E0607, E0617, E0614, E0368, E0689, E0599, E0284, E0283, E0282, E0308,
// plus valid look-alikes that must not error.

use std::collections::HashMap;
use std::ops::Index;

// --- E0620: cast to unsized type ---
fn e0620_casts(arr: &[u8]) {
    let _ = arr as [u8];
    let _ = &1 as dyn Send;
    // Valid look-alike: cast to fat pointer / reference is sized.
    let _ = arr as *const [u8];
}

// --- E0607: thin pointer cast to wide pointer ---
fn e0607_thin_to_fat(p: *const (), arr: *const [u8; 4], bad_arr: *const [i64; 0], wide: *const [u8]) {
    let _ = p as *const [u8];
    let _ = bad_arr as *const [u8];
    // Valid look-alikes: matching array unsizing cast and wide-to-wide cast.
    let _ = arr as *const [u8];
    let _ = wide as *const str;
}

// --- E0617: invalid argument passed to C variadic function ---
extern "C" {
    fn c_variadic(a: i32, ...);
}
fn dummy_fn() {}
fn e0617_variadic() {
    unsafe {
        c_variadic(0, 1u8);
        c_variadic(0, 1.0f32);
        c_variadic(0, dummy_fn);
        // Valid look-alikes: i32, f64, fn pointer.
        c_variadic(0, 1i32);
        c_variadic(0, 1.0f64);
        c_variadic(0, dummy_fn as fn());
    }
}

// --- E0614: type cannot be dereferenced ---
enum SingleEnum { Val(isize) }
fn e0614_deref() {
    let _ = *SingleEnum::Val(1);
    let _ = *dummy_fn;
    // Valid look-alike: deref of reference and Box.
    let r = &1i32;
    let _ = *r;
    let b = Box::new(2i32);
    let _ = *b;
}

// --- E0368: compound assignment not implemented ---
struct NoAssign;
fn e0368_assign<T>(mut t: T, other: T) {
    t += other;
    let mut s = "a";
    s += "b";
    let mut n = NoAssign;
    n += NoAssign;
    // Valid look-alikes: int +=, String += &str, bool &=.
    let mut x = 1i32;
    x += 2;
    let mut owned = String::new();
    owned += "ok";
    let mut b = true;
    b &= false;
}

// --- E0689: ambiguous numeric type method call ---
fn e0689_ambig_num() {
    let _ = (3.).recip();
    let _ = (0..10).filter(|&v| v.pow(2) > 0);
    // Valid look-alikes: suffixed literal and trait method on literal.
    let _ = (3.0f64).recip();
    let _ = 3.to_string();
}

// --- E0599: missing / unsatisfied method ---
trait MissingBound {}
trait HasBlanket { fn blanket_m(self); }
impl<T: Iterator + MissingBound> HasBlanket for T { fn blanket_m(self) {} }
fn make_iter() -> impl Iterator<Item = ()> { core::iter::once(()) }

fn e0599_methods() {
    make_iter().blanket_m();
    let _ = std::backtrace::Backtrace::forced_capture();
    // Valid look-alike: real method on Iterator and Backtrace.
    let _ = make_iter().count();
    let _ = std::backtrace::Backtrace::force_capture();
}

// --- E0283 / E0284 / E0282: inference ambiguity ---
fn e0283_nested_rpit() -> Vec<impl std::fmt::Debug> { panic!() }
// Valid look-alike: bare `impl Debug` with diverging body compiles.
fn ok_bare_rpit() -> impl std::fmt::Debug { panic!() }

fn e0283_map_get_into(m: &HashMap<String, String>) -> bool {
    m.get(&"k".into()).is_some()
}
// Valid look-alike: typed key before borrow.
fn ok_map_get(m: &HashMap<String, String>) -> bool {
    let k: String = "k".into();
    m.get(&k).is_some()
}

fn e0283_collect_qmark() -> Result<Vec<i32>, ()> {
    let arr = [Ok::<i32, ()>(1)];
    let v: Vec<i32> = arr.into_iter().collect()?;
    Ok(v)
}

fn e0284_uninferred_repeat() {
    let _a = [const { String::new() }; _];
}

fn e0282_sum_cast() {
    let _ = vec![1, 2].into_iter().sum() as f64;
    // Valid look-alike: turbofish on sum.
    let _ = vec![1i32, 2].into_iter().sum::<i32>() as f64;
}

fn e0282_or_else() {
    let _ = Ok::<i32, i32>(1).or_else(|_| { panic!() }).unwrap();
    // Valid look-alike: return-annotated or_else.
    let _ = Ok::<i32, i32>(1).or_else(|_| -> Result<i32, i32> { panic!() }).unwrap();
}

// --- E0308: mismatched types ---
trait DynA {}
trait DynB {}
fn e0308_dyn_upcast(a: &dyn DynA, bx: Box<dyn DynA>, bx_ok: Box<dyn DynA + Send>) {
    let _: &dyn DynB = a;
    let _: Box<dyn DynA + Send> = bx;
    // Valid look-alike: dropping auto-trait on Box<dyn>.
    let _: Box<dyn DynA> = bx_ok;
}

struct IdxOnlyU32;
impl Index<u32> for IdxOnlyU32 {
    type Output = ();
    fn index(&self, _: u32) -> &() { &() }
}
fn e0308_index_and_range() {
    let _ = IdxOnlyU32["bad"];
    let _: core::range::Range<u8> = 1..2;
    // Valid look-alikes: matching index type and std::ops::Range.
    let _ = IdxOnlyU32[0u32];
    let _: core::ops::Range<u8> = 1..2;
}

trait AssocTr {
    type Out;
    fn make(&self) -> Self::Out;
}
fn takes_usize(_: usize) {}
fn e0308_assoc<T: AssocTr>(x: T) {
    takes_usize(x.make());
}
// Valid look-alike: constrained associated type.
fn ok_assoc<T: AssocTr<Out = usize>>(x: T) {
    takes_usize(x.make());
}

fn main() {}
