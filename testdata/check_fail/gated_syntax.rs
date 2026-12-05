//~ E0658
// Syntax rustc gates before cfg-stripping: reported even in #[cfg(false)] code.
mod m {
    pub fn f() -> u8 { 1 }
    pub struct S { pub r#match: u8 }
}
reuse m::f;
const {
    assert!(true)
}
trait T {
    final fn g() {}
}
fn yeet_it() -> Option<u8> {
    do yeet
}
#[cfg(false)]
fn hidden() {
    super let a = 1;
    let _ = a.match { _ => 0 };
}
// fine: `reuse` as a name, `super::` paths, raw `match` fields
fn reuse(x: u8) -> u8 { x }
mod inner {
    pub fn h() -> u8 { super::m::f() }
}
fn main() {
    super let b = 2;
    let reuse_ = reuse(b);
    let s = m::S { r#match: 3 };
    let _ = s.r#match + reuse_ + inner::h();
    let _ = Some(1).match { Some(x) => x, None => 0 };
    let _ = yeet_it();
}
