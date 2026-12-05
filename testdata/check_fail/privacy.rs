//~ E0603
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
