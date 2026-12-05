// Trait functions called through a type parameter (`T::f`) have the
// trait's signature with Self as the parameter, which stays rigid.
trait Id {
    fn identity(x: Self) -> Self;
}
trait Make {
    fn make() -> Self;
    fn m(&self) -> u8;
}
fn bad_arg<T: Id>() -> T {
    T::identity(())
}
fn bad_ret<T: Make>() -> u8 {
    T::make()
}
// fine
trait Assoc {
    type Out;
    fn out(x: Self) -> Self::Out;
}
trait Sup {
    fn sup() -> u8;
}
trait Sub: Sup {
    fn sub(x: u8) -> u8;
}
fn a<T: Make>() -> T {
    T::make()
}
fn c<T: Make>(x: &T) -> u8 {
    T::m(x)
}
fn d<T: Assoc>(x: T) -> T::Out {
    T::out(x)
}
fn e<T: Sub>() -> u8 {
    T::sub(T::sup())
}
fn f<T>(x: T) -> T
where
    T: Id,
{
    T::identity(x)
}
fn main() {}
