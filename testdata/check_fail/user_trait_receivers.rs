// E0599: a method of a user trait on a std type no impl of the trait covers
// (an impl for `u8` does not give `i32`, `&i32` or `()` the method), and any
// method other than the Fn-trait and Clone ones on a fn item or constructor.
#![allow(dead_code, unused_variables, path_statements)]
struct Foo;
struct T2(u8, i32);
enum E { Tu(u8) }
fn foo() -> Foo { Foo }
impl Foo { fn bar(&self) {} }
trait Tr { fn f(&self); }
impl Tr for u8 { fn f(&self) {} }
trait Blanket { fn g(&self) {} }
impl<T> Blanket for T {}
trait ForRef { fn h(&self); }
impl ForRef for &u16 { fn h(&self) {} }
trait Konst { const K: u8; }
impl Konst for u32 { const K: u8 = 1; }
fn a() { foo.bar(); }
fn b() { Some.nonexistent_method(); }
fn c() { T2.foo(); }
fn d() { E::Tu.foo(); }
fn e() { ().f(); }
fn f() { 1i32.f(); }
fn g() { let x = &1i32; x.f(); }
// fine
fn h() { 1u8.f(); }
fn i() { foo().bar(); }
fn j() { 1i64.g(); ().g(); }
fn k() { let r = &1u16; r.h(); }
fn l() { let _ = u32::K; }
fn m() { let c = foo.clone(); }
fn main() {}
