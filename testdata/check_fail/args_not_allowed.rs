//~ E0109
mod module {
    pub enum E { Variant }
}
struct S;
impl S {
    fn f() -> Self<u32> { S }
    fn g() -> Self { Self::<u8> }
}
type A = u32<i32>;
type B = u32<'static>;
type C = usize<3>;
type D = bool<'static, u8>;
fn p<T>(_: T<u8>) {}
fn main() {
    let _ = module::<i32>::E::Variant;
    let c1 = 5;
    let _ = c1::<()>;
    // fine: arguments on types, functions and variants that take them
    let _v = Vec::<u8>::new();
    let _o = Option::<u8>::None;
    let _g: m::G<u8> = m::G(1);
    let _s: shadow::u32<u8> = shadow::u32(1);
    let id = |x: u8| x;
    let _ = id(1);
}
mod m {
    pub struct G<T>(pub T);
}
mod shadow {
    #[allow(non_camel_case_types)]
    pub struct u32<T>(pub T);
}
