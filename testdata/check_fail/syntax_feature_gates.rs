// E0658: unstable syntax and attributes without `#![feature]`: negative
// impls, associated type defaults, transparent unions, default field
// values, `#[used(linker)]`, `#[link(.., cfg(..))]`, gated `#[doc(..)]`
// items, raw pointer `self`, `X..` in slice patterns, inner macro
// attributes, meta-variable expressions; and `derive`/`test` on items they
// do not apply to (E0774, no code).
#![allow(unused)]
trait MyTrait {}
impl !MyTrait for u32 {}
trait A { type Bar = u8; }
#[repr(transparent)]
union U { a: u8 }
struct S { field1: i32 = 42, f2: u8 }
struct T(u8 = 3);
#[used(linker)]
static X: u8 = 0;
#[link(name = "foo", cfg(false))]
extern "C" {}
struct P;
impl P { fn foo(self: *const Self) {} }
trait Q { fn bar(self: *mut Self); }
fn g(x: [u8; 3]) { if let [a @ 3.., ..] = x {} }
mod inner { #![derive(Debug)] }
#[doc(cfg(unix))]
fn h() {}
#[doc(notable_trait)]
trait N {}
#[doc(masked)]
extern crate core as c2;
macro_rules! mm { ($e:expr) => { ${ count($e) } }; }
#[derive(Debug)]
fn k() {}
#[test]
struct W;
// fine
#[used]
static Y: u8 = 0;
#[doc(hidden)]
fn l() {}
#[link(name = "m")]
extern "C" {}
#[repr(C)]
union V { a: u8 }
trait B { type C; }
impl P { fn m(self: Box<Self>) {} }
fn n(x: [u8; 3]) { if let [a @ 3..=4, .., y] = x {} }
#[derive(Debug)]
struct Z;
fn main() {}
