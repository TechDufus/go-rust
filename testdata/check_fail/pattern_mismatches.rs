//~ E0308
struct Foo;
struct S(u32, u32);
fn foo(&_a: Foo) {}
fn rng(x: u8) {
    match x {
        0u8..=3i8 => (),
        _ => (),
    }
}
fn pat(s: S) {
    match s {
        S(&(mut _y), _v) => {}
    }
}
fn unit_tail() {
    if true {
        Err(1)
    }
}
mod m {
    pub struct Foo;
    impl Foo {
        pub fn bar(&self) -> bool { true }
    }
}
fn method() {
    let _: () = m::Foo.bar();
}
// fine: `&` patterns on references, through match ergonomics, and ranges
fn fine(r: &u8, o: Option<&u8>, s: &[u8]) -> u8 {
    let &a = r;
    let b = match o {
        Some(&x) => x,
        None => 0,
    };
    let mut n = 0;
    for &x in s {
        n += x;
    }
    let c = match &Some(&5u8) {
        Some(&y) => y,
        None => 0,
    };
    match a {
        0u8..=3 => 1,
        4..=u8::MAX => b + n + c,
    }
}
fn main() {}
