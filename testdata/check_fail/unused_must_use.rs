//~ noncode:3
#![deny(unused_must_use)]
#[must_use]
struct Token(u8);
#[must_use = "check it"]
fn checked() -> u8 { 1 }
fn r() -> Result<u8, ()> { Ok(1) }
fn t() -> Token { Token(1) }
fn main() {
    r();
    t();
    checked();
    let _ = r();
    r().unwrap();
    #[allow(unused_must_use)]
    r();
    Some(1).map(|x| x);
}
