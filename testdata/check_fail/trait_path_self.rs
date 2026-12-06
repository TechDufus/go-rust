// E0277: a trait method called through the trait's path (`Tr::f(x)`)
// takes Self from the first argument declared `Self`, `&Self` or
// `&mut Self`, which must implement the trait; rustc points at it.
#![allow(dead_code)]
trait Tr {
    fn op(&self) {}
    fn st(x: Self) where Self: Sized {}
    fn mv(&mut self, n: u8) {}
}
struct S;
struct T;
impl Tr for S {}
fn a() { Tr::st(T); }
fn b() { Tr::op(&T); }
fn c(t: &mut T) { Tr::mv(t, 1); }
fn d() { Tr::op(&5u8); }
// fine
fn e(t: &mut S) { Tr::st(S); Tr::op(&S); Tr::mv(t, 1); }
fn f<X: Tr>(x: &X) { Tr::op(x); }
fn main() {}
