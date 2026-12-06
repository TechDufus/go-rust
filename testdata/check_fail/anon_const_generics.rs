// Anonymous constants in types and const arguments may use a bare generic
// parameter in at most one level of braces, never a named lifetime
// parameter, and never `Self` when it depends on generic parameters (an
// impl over `E<'a>` or `W<'_>`, a generic struct, a trait). A repeat
// expression's length may use such a `Self`.
#![allow(unused)]
struct A<const N: usize>;
fn foo<const N: usize>() -> A<{ { N } }> { A::<1> }
fn f<const N: usize>() {}
fn g<const N: usize>() {
    f::<{ N }>();
    f::<{ { N } }>();
}
struct R<'a>(&'a ());
impl<'a> R<'a> {
    const N: usize = 3;
    fn rep(&self) { let _b = [0; Self::N]; }
}
struct E<'a> { _s: &'a usize }
impl<'a> E<'a> {
    const L: usize = 2;
    fn lfn(&self) -> [char; Self::L] { loop {} }
}
struct W<'a> { data: &'a [u8; Self::SIZE] }
impl W<'_> { const SIZE: usize = 14; }
struct C;
impl C {
    const L: usize = 2;
    fn ok(&self) -> [char; Self::L] { loop {} }
}
trait Baz { fn hey(); }
impl Baz for u16 { fn hey() { let _: [u8; std::mem::size_of::<Self>()]; } }
struct Bar<T>(T);
impl<T> Baz for Bar<T> { fn hey() { let _: [u8; std::mem::size_of::<Self>()]; } }
fn lt<'a>() -> &'a () {
    f::<{ let _: &'a (); 3 }>();
    f::<{ let _: &'static (); 3 }>();
    &()
}
fn main() {}
