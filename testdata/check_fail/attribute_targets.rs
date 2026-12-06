// Built-in attributes on a kind of node they do not apply to: an error
// (no code), or an unused_attributes warning (`cold` off functions,
// `must_use` on modules, `inline` on required trait methods), reported at
// the attribute name; `derive`/`test` at crate level at the `#`.
#![derive(Debug)]
#![test]
#![inline]
#![repr(C)]
#![used]
#![deny(unused_attributes)]
#![allow(dead_code)]
#[cold] struct A;
#[inline] struct B;
#[inline] const C: u8 = 0;
#[track_caller] struct D;
#[used] fn e() {}
#[repr(transparent)] fn f() {}
#[repr(packed)] enum G { X }
#[repr(u8)] struct H(u8);
#[repr(align(16))] type I = u8;
enum J { #[inline] V, #[repr(u8)] W }
trait K { #[inline] fn req(); #[cold] fn req2(); #[inline] const X: u8; #[inline] type T; }
struct N;
impl K for N { fn req() {} fn req2() {} #[inline] const X: u8 = 0; #[inline] type T = u8; }
#[inline] mod m { #![used] }
#[must_use] mod n {}
#[cold] static S: u8 = 0;
#[inline] static A2: u8 = 0;
#[track_caller] trait D2 {}
#[used] const E2: u8 = 0;
#[repr(C)] const J2: u8 = 0;
#[repr(u8)] union K2 { a: u8 }
extern "C" { #[inline] fn ext(); #[cold] fn ext2(); }
// fine
#[inline] fn ok1() {}
#[cold] fn ok2() {}
#[track_caller] fn ok3() {}
#[used] static OK4: u8 = 0;
#[repr(C)] struct Ok5(u8);
#[repr(u8)] enum Ok6 { A }
#[repr(transparent)] struct Ok7(u8);
#[repr(align(8))] struct Ok8;
#[repr(C, packed)] struct Ok9(u8);
#[repr(C)] union Ok10 { a: u8 }
#[must_use] struct Ok11;
#[must_use] trait Ok12 {}
#[must_use] fn ok13() -> u8 { 0 }
trait Ok14 { #[inline] fn p() {} #[track_caller] fn tc(); }
impl Ok7 { #[must_use] #[inline] #[track_caller] fn m(&self) -> u8 { 0 } }
fn main() {}
