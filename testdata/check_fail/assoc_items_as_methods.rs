// E0599: an associated function (no `self`) or constant of a user trait
// implemented for a std type is not a method, and no scalar has
// `as_ref`/`as_mut`.
#![allow(unused)]
trait Trait {
    fn func() {}
    const K: u8 = 1;
}
impl Trait for i32 {}
trait Meth { fn m(&self) {} }
impl Meth for i32 {}
fn a() {
    let x: i32 = 123;
    x.func();
    x.K();
    0u8.as_ref();
    let c = 'c';
    c.as_mut();
}
// fine
fn b() {
    let x: i32 = 1;
    x.m();
    let _ = i32::func();
    let _ = <i32 as Trait>::K;
    let s = String::new();
    let _: &str = s.as_ref();
}
fn main() {}
