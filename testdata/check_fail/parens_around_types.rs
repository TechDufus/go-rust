// unused_parens around types and array lengths; parentheses around
// `dyn`/`impl` types are left alone (they may be needed).
#![deny(unused_parens)]
#![allow(dead_code)]
struct Foo;
fn a(_x: (Foo)) {}
fn b() -> (u8) {
    1
}
fn c() {
    let _x: ([u32; 3]) = [1, 2, 3];
    let _y: Vec<(u8)> = vec![];
    let _z: &(u8) = &1;
}
// fine
fn d(_x: (u8, u8), _y: ()) {}
fn e(_f: &(dyn Fn() + Send)) {}
fn f() -> impl Fn() -> (u8) {
    || 1
}
fn main() {
    let _x: [u8; (3)] = [0; 3];
    let _y: ([u8; 2]) = [0; 2];
}
