// A type parameter of a function that no parameter, return type, bound or
// where clause mentions can only be fixed by a turbofish: each body that
// uses such a function without one gets E0282 at the function's name.
use std::marker::PhantomData;
fn foo<X>() {}
fn two<T, U>(_: U) {}
mod m {
    pub fn inner<T>() -> u8 {
        0
    }
}
fn a() {
    foo();
}
fn b() {
    two(1u8);
}
fn c() -> u8 {
    m::inner()
}
fn d() {
    let f = foo;
    f();
}
// fine: a turbofish, a parameter, the return type, a PhantomData argument
fn ret<T: Default>() -> T {
    T::default()
}
fn param<T>(_: T) {}
fn phantom<T>(_: PhantomData<T>) {}
fn bounded<T>()
where
    T: Copy,
{
}
fn ok() {
    foo::<u8>();
    two::<u8, _>(1u8);
    param(1u8);
    let _: u8 = ret();
    phantom(PhantomData::<u8>);
    let _ = m::inner::<i8>();
}
fn main() {
    a();
    b();
    let _ = c();
    d();
    ok();
    bounded::<u8>();
}
