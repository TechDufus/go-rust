//~ E0255 E0403 E0124 E0415 E0416 E0408 E0592
mod m {
    pub fn h() {}
}
use m::h;
fn h() {}
struct P<T, T>(T);
fn g<'a, 'a>(_: &'a u8) {}
struct F {
    a: u8,
    a: u16,
}
fn params(x: u8, x: u8) {}
fn pat(p: (u8, u8)) {
    let (y, y) = p;
}
fn alt(o: Option<u8>) {
    match o {
        Some(z) | None => {}
    }
}
struct I;
impl I {
    fn k(&self) {}
    fn k(&self) {}
}
// fine: shadowing in separate patterns, same name in other scopes
fn fine(p: (u8, u8), o: Option<u8>) {
    let (a, b) = p;
    let a = a + b;
    match o {
        Some(v) | Some(v) => {
            let _ = (a, v);
        }
        None => {}
    }
}
fn main() {}
