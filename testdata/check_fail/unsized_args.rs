// E0277 (Sized): a type parameter not declared ?Sized (also `impl Trait`)
// bound to `str` or a slice through a reference argument or a turbofish,
// an unsized type argument of a type segment (`Option::<[u8]>::None`),
// std's `Path` as a parameter, and `self` by value in a trait's default
// method when the trait does not imply `Self: Sized`; a `?` bound on a
// trait other than `Sized` has a code-less error at the `?`.
#![allow(unused)]
use std::path::Path;
use std::fmt::Display;
fn foo<T>(_: &T) {}
fn mfoo<T>(_: &mut T) {}
fn qfoo<T: ?Sized>(_: &T) {}
fn ifoo(_: &impl Display) {}
fn jfoo(_: &(impl Display + ?Sized)) {}
fn ref_arg<T: ?Send>(_: &T) {}
fn r2<T: ?Sized>(_: &T) {}
trait Foo {
    fn foo(self) -> i32 { 1 }
}
trait Bar: Sized {
    fn bar(self) -> i32 { 1 }
}
trait Baz {
    fn baz(self) -> i32 where Self: Sized { 1 }
    fn req(self);
}
fn f(p: Path) {}
fn a() { foo(""); }
fn b(s: &[u8]) { foo(s); }
fn c(v: &mut [u8]) { mfoo(v); }
fn d() { ifoo("x"); }
fn e() { ref_arg::<[i32]>(&[5]); }
trait W: Foo { fn w(self) -> i32 { 1 } }
fn g() { let _ = Option::<[u8]>::None; }
// fine
trait Q: Clone + std::fmt::Debug { fn q(self) -> i32 { 1 } }
trait V: Bar { fn v(self) -> i32 { 1 } }
trait X: Copy + Default { fn x(self) {} }
trait Y where Self: Into<String> { fn y(self) -> String { self.into() } }
fn k() { qfoo(""); jfoo("x"); r2::<[i32]>(&[5]); foo(&"x"); foo(&String::new()); }
fn l() { let _ = Option::<&[u8]>::None; let _ = Vec::<u8>::new(); }
fn m(p: &Path) {}
fn main() {}
