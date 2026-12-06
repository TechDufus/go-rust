// E0599: an associated function (no `self`) called as a method, from an
// inherent impl or a trait impl, also through a reference, when nothing
// else (derives, std traits) may provide a method of that name.
#![allow(unused)]
struct A {}
impl A {
    fn hello(_a: i32) {}
    fn new(_x: u8) -> A { A {} }
    fn m(&self) {}
}
struct G<T>(T);
impl<T> G<T> {
    fn default_hello() {}
}
trait Tr { fn foo(); }
impl Tr for A { fn foo() {} }
fn a(x: A) { x.hello(1); }
fn b(x: A) { let _ = x.new(1); }
fn c(x: G<u8>) { x.default_hello(); }
fn d(x: &A) { x.hello(1); }
fn e(x: A) { x.foo(); }
// fine
fn f(x: A) { x.m(); A::hello(1); }
#[derive(Clone)]
struct C;
impl C { fn clone_it() {} fn clone() {} }
fn g(x: C) { let _ = x.clone(); }
fn main() {}
