mod outer {
    fn hidden() {}
    pub fn shown() {
        inner::deep(); // fine: a module sees its own private child module
        hidden();
    }
    struct Secret;
    pub struct Open;
    const LIMIT: u32 = 3;
    mod inner {
        pub fn deep() {
            super::hidden(); // fine: a child sees its ancestors' private items
        }
    }
    pub mod public {
        pub fn f() {}
        fn g() {}
    }
}

use outer::Secret; // E0603: struct `Secret` is private

fn main() {
    outer::shown();
    outer::hidden(); // E0603: function `hidden` is private
    let _ = outer::Open;
    let _ = outer::LIMIT; // E0603: constant `LIMIT` is private
    outer::inner::deep(); // E0603: module `inner` is private
    outer::public::f();
    outer::public::g(); // E0603: function `g` is private
}

mod shadow {
    use core::hash; // private import: occupies only the type namespace
    pub fn hash(b: &[u8]) -> usize {
        let _ = core::mem::size_of::<&dyn hash::Hasher>();
        b.len()
    }
}

fn uses_shadow() -> usize {
    let _: Option<&dyn shadow::hash::Hasher> = None; // E0603: module import `hash` is private
    shadow::hash(b"ok") // fine: the pub fn owns the value namespace
}
