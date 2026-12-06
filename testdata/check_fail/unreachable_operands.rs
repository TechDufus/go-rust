// unreachable_code inside expressions: an operand after a diverging one is
// an "unreachable expression"; when the last operand diverges, the call
// ("unreachable call", at the method name for a method call), tuple or
// `return` is. The `!` type is stable in parameters and lets.
#![allow(unused_variables, dead_code)]
#![deny(unreachable_code)]
struct Foo;
impl Foo {
    fn foo(&self, x: !, y: usize) {}
    fn bar(&self, x: !) {}
}
fn foo(x: !, y: usize) {}
fn bar(x: !) {}
fn a() { foo(return, 22); }
fn b() { bar(return); }
fn c() { Foo.foo(return, 22); }
fn d() { Foo.bar(return); }
fn e() -> (u8, !) { (1, loop {}) }
macro_rules! early_return { () => { return () } }
fn f() { return early_return!(); }
fn h() { foo(panic!(), 1) }
fn i() -> u8 { 1 + return }
// fine
fn g(x: u8) -> u8 { let n: ! = panic!(); }
fn main() {}
