// E0282/E0283: a type parameter nothing can fix, reported at the path: an
// associated function's own parameter (also through `Self::`), a parameter
// of the impl when called through the type without arguments (also a type
// alias), and a bounded function parameter (E0283).
#![allow(unused)]
struct Ty<T>(T);
impl<T> Ty<T> {
    fn new() {}
    fn mk(x: T) -> Self { Ty(x) }
    fn own<U>() {}
    fn b() { Self::own(); }
    fn c() -> Self { loop {} }
}
struct S;
impl S {
    fn own<U>() {}
    fn b() { Self::own(); }
}
fn bar<T: Default>() -> u8 { 0 }
fn ret<T>() -> Option<T> { None }
type Alias<T> = Ty<T>;
fn a() { let _ = bar(); }
fn d() { Ty::new(); }
fn e() { Ty::<u8>::own(); }
fn f() { Alias::new(); }
fn g() { S::own(); }
// fine
fn h() { Ty::<u8>::new(); Ty::<u8>::own::<i8>(); S::own::<u8>(); let _: Option<u8> = ret(); }
fn i() { let _ = Ty::mk(1); let _: Ty<u8> = Ty::c(); let _ = bar::<u8>(); }
type Fixed = Ty<u8>;
fn j() { Fixed::new(); Alias::<u8>::new(); }
struct W<T>(T);
impl<T> W<T> { fn k() { Self::m(); W::<T>::m(); Ty::<T>::new(); } fn m() {} }
fn main() {}
