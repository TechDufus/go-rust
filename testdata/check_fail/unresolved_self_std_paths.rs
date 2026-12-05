// `Self::X` outside an impl, trait or type definition, and a path into
// std or core through a module their root does not have, are E0433.
fn a(_s: &Self::Id) {}
type Alias = Self::Target;
const FOO2: u32 = Self::bar();
fn b() {
    let _map = std::hahmap::HashMap::<u8, u8>::new();
    let _t = std::sync_error::atomic::AtomicBool::new(true);
    let _ = core::nope::X;
}
// fine: Self inside impls, traits and type definitions, real std modules,
// and a user module named std
struct S {
    next: Option<Box<Self>>,
}
impl S {
    const C: u32 = Self::D;
    const D: u32 = 1;
    fn new() -> Self {
        S { next: None }
    }
}
trait T {
    type Id;
    fn id(_: &Self::Id) {}
}
enum E {
    A = 1,
    B = Self::A as isize + 1,
}
mod shadow {
    mod std {
        pub mod mine {
            pub fn f() {}
        }
    }
    pub fn g() {
        self::std::mine::f();
    }
}
fn main() {
    let _ = std::collections::HashMap::<u8, u8>::new();
    let _ = core::f64::consts::PI;
    let _ = std::cmp::max(1, 2);
    let _ = (S::new(), S::C, E::B as u8);
    shadow::g();
}
