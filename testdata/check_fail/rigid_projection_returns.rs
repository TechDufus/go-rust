// E0308: a body returning a concrete value where the return type is an
// associated type nothing fixes: `Self::X` in a trait's default method
// (reported at the body, or its tail) and `T::X` / `<T as Tr>::X` of a type
// parameter of the function (reported at the return type).
#![allow(dead_code, unused_variables)]
trait Tr {
    type Out;
    fn a() -> Self::Out {}
    fn b(&self) -> Self::Out {}
    fn c() -> <Self as Tr>::Out {}
    fn d() -> Self::Out { () }
}
fn f<T: Tr>() -> T::Out {}
fn g<T: Tr>(_: &T) -> <T as Tr>::Out {}
fn h<T>() -> T::Out where T: Tr {}
fn i<T: Tr>() -> T::Out { 1 }
// fine
struct X;
impl Tr for X { type Out = (); fn a() -> Self::Out {} fn d() -> <X as Tr>::Out {} }
trait Tr2 { type A; }
impl Tr2 for X { type A = (); }
fn j() -> <X as Tr2>::A {}
fn k<T: Tr<Out = ()>>() -> T::Out {}
fn l<T: Tr>() -> T::Out { loop {} }
fn m<T: Tr>(x: T::Out) -> T::Out { x }
macro_rules! never { () => { loop {} } }
fn n<T: Tr>() -> T::Out { never!() }
fn main() {}
