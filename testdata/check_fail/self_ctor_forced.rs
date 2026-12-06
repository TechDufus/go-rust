// E0597: `Self(&x)` in an impl whose self type is written with a reference
// argument (`impl A<&'static u8>`, `impl<'a> A<&'a u16>`, `impl A<&u32>`): that
// lifetime outlives the method, so the field cannot borrow a local.
#![allow(unused)]
struct A<T>(T);
impl A<&'static u8> {
    fn f() { let x = 0; Self(&x); }
}
impl<'a> A<&'a u16> {
    fn g() { let x = 0; Self(&x); }
}
struct B<T>(T);
impl<T> B<T> {
    fn h(t: T) -> Self { let x = 0; let _ = A(&x); Self(t) }
}
impl B<&u32> {
    fn i() { let x = 0; Self(&x); }
}
// fine: an impl over a type parameter
impl<T> B<T> {
    fn j(t: T) { let x = 0; let _ = B(&x); }
}
fn main() {}
