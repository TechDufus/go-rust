//~ E0433
mod existent {
    pub fn f() {}
}
enum E {
    V,
}
struct S(#[stable::skip] u8);
#[existent::nonexistent]
fn a() {}
fn main() {
    let _map = HashMap::<u8, u8>::new();
    let _ = crate::linux::system::Y;
    E::V::associated_item;
    existent::g::h();
    let _ = Nope::CONST;
    #[rustfmt::skip]
    let _ok = 1;
    #[clippy::all]
    let _ok2 = 2;
}
