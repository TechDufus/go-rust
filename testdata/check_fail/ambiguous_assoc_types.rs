//~ E0223
trait Tr { type Ty; fn mk() -> Self::Ty; }
struct S;
impl Tr for S {
    type Ty = u8;
    // fine: in a trait impl, Self::Ty is the trait's
    fn mk() -> Self::Ty { 0 }
}
impl S {
    fn f(self) -> Self::Ty { 0 }
}
fn g(_: <S>::Ty) {}
fn k() {
    let _ = f32::consts::PI;
    let _ = String::from::utf8;
    let _: S::Ty;
}
mod shape {
    pub mod inner { pub const N: u8 = 1; }
}
enum E { A(u8) }
// fine: generic parameters, qualified paths, module paths, variants
fn ok<T: Tr>(_: T::Ty, _: <S as Tr>::Ty) {
    let _ = std::f32::consts::PI;
    let _ = shape::inner::N;
    let _ = E::A(1);
    let _ = <S as Tr>::mk();
    let _ = String::from("x");
}
fn main() {}
