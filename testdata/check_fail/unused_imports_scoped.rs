// unused_imports judged per module: an import of an inline module is unused
// when that module's code (its items, nested modules, the crate's macro
// definitions, other imports through it) does not name it, even if the name
// appears elsewhere in the file; lint levels of enclosing modules apply.
#![deny(unused_imports)]
#![allow(non_upper_case_globals)]
#[allow(dead_code)]
mod a {
    pub static x: isize = 3;
    pub static y: isize = 4;
    pub mod inner {
        pub fn f() {}
    }
}
mod b {
    use crate::a::x;
    #[allow(unused_imports)]
    use crate::a::y;
}
#[allow(unused_imports)]
mod c {
    use crate::a::x;
    #[deny(unused_imports)]
    use crate::a::y;
}
mod d {
    use crate::a::x; // used below
    use crate::a::inner; // used through `inner::f`
    pub fn g() -> isize {
        inner::f();
        x
    }
}
fn main() {
    let _ = a::y;
    d::g();
}
