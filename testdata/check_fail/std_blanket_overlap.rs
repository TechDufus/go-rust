// User impls that overlap std blanket impls (E0119): `From<I>` for a type
// I may be (also when its only bound is Sized), and `Into<U>` for any U.
struct S;
impl<I> From<I> for S {
    fn from(_: I) -> S { S }
}
struct GenX<A>(A);
impl<A> Into<A> for GenX<A> {
    fn into(self) -> A { self.0 }
}
struct T2;
impl<I: Sized> From<I> for T2 {
    fn from(_: I) -> T2 { T2 }
}
// fine?
struct B;
trait Local {}
impl<I: Local> From<I> for B {
    fn from(_: I) -> B { B }
}
struct C;
impl<I: Iterator> From<I> for C {
    fn from(_: I) -> C { C }
}
struct D;
impl Into<u8> for D {
    fn into(self) -> u8 { 0 }
}
struct E<A>(A);
impl<A> From<Vec<A>> for E<A> {
    fn from(v: Vec<A>) -> E<A> { E(v.into_iter().next().unwrap()) }
}
fn main() {}
