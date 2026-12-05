//~ E0433
mod outer {
    mod inner {
        struct Example(super::super::super::Impl);
        fn f() -> u8 {
            super::super::super::g()
        }
        // fine: two levels reach the crate root
        struct Ok(super::super::Impl);
        fn h() -> u8 {
            super::super::g()
        }
    }
}
fn g() -> u8 {
    1
}
struct Impl;
fn main() {
    let _ = self::g();
}
