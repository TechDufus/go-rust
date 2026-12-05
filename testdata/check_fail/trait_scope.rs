//~ E0599
mod lib {
    pub trait Tr {
        fn a(&self) -> u8;
        fn b(&self) -> u8 { 1 }
    }
    pub trait Hidden {
        fn h(&self) {}
    }
    pub struct X;
    impl Tr for X {
        fn a(&self) -> u8 { 0 }
    }
    impl Hidden for X {}
}
mod user {
    use crate::lib::X;
    pub struct Y;
    impl crate::lib::Tr for Y {
        fn a(&self) -> u8 { self.b() }
    }
    pub fn f(x: &X) {
        x.a();
    }
}
mod user2 {
    use crate::lib::Tr as _;
    use crate::lib::*;
    pub fn g(x: X) -> u8 { x.a() + x.b() }
    fn inner(x: crate::lib::X) {
        use crate::lib::Hidden;
        x.h();
    }
}
mod user3 {
    use crate::lib::{X, Tr as Renamed};
    pub fn g(x: X) -> u8 { x.a() }
}
fn main() {
    use lib::Tr;
    lib::X.a();
}
