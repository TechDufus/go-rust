//~ E0539 E0565
#![crate_type = "bin"]
#[cold = true]
fn a1() {}
#[track_caller(1)]
fn a2() {}
#[non_exhaustive(x)]
struct A3;
#[repr]
struct A4;
#[repr = "C"]
struct A5;
#[repr("C")]
struct A6;
#[repr(uwu)]
struct A7;
#[repr(align)]
struct A8(u8);
#[repr(align = 8)]
struct A9(u8);
#[must_use()]
fn b1() {}
#[inline(unknown)]
fn b2() {}
#[deprecated = b"x"]
fn b3() {}
#[deprecated("since")]
fn b4() {}
extern "C" {
    #[link_name]
    fn b5();
}
#[link]
extern "C" {}
#[link = "foo"]
extern "C" {}
#[macro_use = "2700"]
struct B8;
#[cfg]
struct C1;
#[cfg = 10]
struct C2;
#[cfg(crate)]
struct C3;
#[cfg(any(foo, foo::bar))]
struct C4;
#[cfg(foo(bar))]
struct C5;
#[cfg_attr]
struct C6;
#[cfg_attr()]
struct C7;
#[no_mangle(x)]
fn d1() {}
#[must_use = "use it"]
#[repr(C, align(8))]
#[deprecated(since = "1.0", note = "x")]
#[cfg_attr(all(), derive(Clone))]
#[cfg(not(any(foo, bar = "x")))]
struct Fine;
#[cold]
#[track_caller]
#[inline(always)]
#[must_use]
fn fine() {}
// fine: a macro call as the value
#[deprecated = concat!("old", "")]
fn old() {}
fn main() {}
