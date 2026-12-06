// dead_code for members: variants no expression constructs (matching one
// in a pattern does not), and fields nothing reads (derived Debug and
// Clone do not count; PartialEq and repr structs are not judged).
#![deny(dead_code)]
#[derive(Debug, Clone)]
struct A {
    f: u8,
    g: u8,
}
enum E {
    Used,
    Matched,
    Never,
    AlsoNever(u8),
}
union U {
    x: usize,
    flag: bool,
}
struct Reads {
    a: u8,
    b: u8,
}
#[derive(PartialEq)]
struct Derived {
    p: u8,
}
#[repr(C)]
struct Repr {
    q: u8,
}
pub struct Pub {
    pub r: u8,
    s: u8,
}
fn main() {
    let a = A { f: 1, g: 2 };
    let _ = format!("{:?}", a.clone());
    let e = E::Used;
    match e {
        E::Matched => {}
        _ => {}
    }
    let u = U { x: 1 };
    let _ = unsafe { u.x };
    let r = Reads { a: 1, b: 2 };
    let Reads { a, .. } = r;
    let _ = (a, r.b);
    let _ = Derived { p: 1 } == Derived { p: 2 };
    let _ = Repr { q: 1 };
    let _ = Pub { r: 1, s: 2 };
    let w = Upd { kept: 1, copied: 2 };
    let v = Upd { kept: 3, ..w };
    let _ = v.kept;
}
// a struct update (`..w`) does not read the fields it copies
struct Upd {
    kept: u8,
    copied: u8,
}
