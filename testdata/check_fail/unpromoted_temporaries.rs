//~ E0716
// A borrow given a `&'static` type of a value rustc does not promote (a call,
// a method call, vec![..]) is a temporary dropped while borrowed.
const fn bar() -> u8 { 1 }
fn id<T>(x: T) -> T { x }
const C: u8 = 3;
struct P(u8);
fn main() {
    let _a: &'static u8 = &(bar() + 1);
    let _b: &'static i32 = &(5_i32.wrapping_add(3));
    let _c: &'static Vec<u8> = &vec![1, 2];
    let _d: &'static u32 = &{ 3 };
    let _e: &'static u8 = &id(3);
    let _f: &'static u32 = unsafe { &std::mem::transmute(3.0f32) };
    // fine: promotable constants
    let _g: &'static u8 = &(1 + 2);
    let _h: &'static u8 = &C;
    let _i: &'static Option<u8> = &Some(3);
    let _j: &'static P = &P(4);
    let _k: &'static [u8] = &[1, 2, 3];
    let _l: &'static str = "x";
    let _m: &u8 = &bar();
    let _n: &'static u8 = &u8::max_value();
    // std calls rustc does not promote, and the ones it does
    let _o: &'static std::time::Duration = &std::time::Duration::from_secs(1);
    let _p: &'static std::ptr::NonNull<u8> = &std::ptr::NonNull::dangling();
    let _q: &'static *const u8 = &std::ptr::null();
    let _r: &'static *mut u8 = &null_mut();
    let _s: &'static u8 = &max_value();
    let _t: &'static std::num::Wrapping<u8> = &std::num::Wrapping(1);
}
use std::ptr::null_mut;
fn max_value() -> u8 { 1 }
