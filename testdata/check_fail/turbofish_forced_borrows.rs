// E0597: a method type parameter forced to an outer-lifetime reference by a
// turbofish (`a.method::<&'static u32>(b, &c)`), or a qualified call whose
// self type or trait argument is one (`<&'a u32 as Tr<_>>::method(&a, ..)`,
// `<_ as Tr<&'a u32>>::method(a, &b, ..)`), cannot take a borrow of a
// local; inside a closure rustc points at the captured local. Calls through
// a local bound to such a path (`let f = S::<&'static u32>; f(&c)`) too.
#![allow(dead_code, unused_variables)]
trait Bazoom<T>: Sized {
    fn method<U>(self, arg: T, arg2: U) {}
}
impl<T, U> Bazoom<U> for T {}
fn a() {
    let (x, y, c) = (22, 44, 66);
    x.method::<&'static u32>(y, &c);
}
fn b<'a>(_d: &'a u32) {
    let (x, y, c) = (22, 44, 66);
    x.method::<&'a u32>(y, &c);
}
fn c<'a>(_d: &'a u32) {
    let (x, y, c) = (22, 44, 66);
    <&'a u32 as Bazoom<_>>::method(&x, y, c);
}
fn d<'a>(_d: &'a u32) {
    let (x, y, c) = (22, 44, 66);
    <_ as Bazoom<&'a u32>>::method(x, &y, c);
}
fn e<'a>(_d: &'a u32) {
    let x = 22;
    let _f = || {
        <&'a u32 as Bazoom<_>>::method(&x, 44, 66);
    };
}
fn f<'a>(_d: &'a u32) {
    let _f = || {
        let c = 66;
        22.method::<&'a u32>(44, &c);
    };
}
struct S<T>(T);
fn f2() {
    let c = 66;
    let f = S::<&'static u32>;
    f(&c);
    let x = <&'static u32 as Bazoom<_>>::method;
    x(&c, 44, 66);
}
// fine
fn g() {
    let (x, y, c) = (22, 44, 66);
    x.method::<&u32>(y, &c);
    <&u32 as Bazoom<_>>::method(&x, y, c);
}
fn h<'a>(x: &'a u32, c: &'a u32) {
    22.method::<&'a u32>(44, c);
    <&'a u32 as Bazoom<_>>::method(x, 44, 66);
}
fn h2() {
    let c = 66;
    let f = S::<&u32>;
    f(&c);
}
fn main() {}
