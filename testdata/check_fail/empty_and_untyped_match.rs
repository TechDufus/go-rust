// E0004: an empty `match` on a type that has values (scalars, `()`, `Option`,
// references even to empty types, raw pointers), and a match on an untyped
// integer literal (i32) that misses values.
#![allow(unreachable_patterns, unused_variables, dead_code)]
enum Void {}
struct A;
struct S { f: u8 }
fn a(x: bool) { match x {} }
fn b() { match () {} }
fn c(x: Option<u8>) { match x {} }
fn d(a: &A) { match a {} }
fn e(x: *const Void) { match x {} }
fn f() { match 0 { 1 => () } }
fn g(x: i8) { match x { -16..=0 => {} } }
fn h(t: (bool, bool)) { match t { (true, true) => {} (false, _) => {} } }
fn i() { match (A, 1u8) {} }
// all variants and arms removed by cfg: the match is empty, as in rustc
enum B {
    #[cfg(feature = "x")]
    D,
}
fn j(b: &B) -> u8 {
    match b {
        #[cfg(feature = "x")]
        B::D => 1,
    }
}
// fine
fn k(v: Void) -> u8 { match v {} }
fn l(x: u8) { match x { 0 => {} 1..=255 => {} } }
fn m(t: (bool, bool)) { match t { (true, _) => {} (false, _) => {} } }
fn n() { match 0 { 1 => {} _ => {} } }
fn o() -> u8 { match 300u16 { 0..=u16::MAX => 1 } }
fn p(x: (Void, u8)) {}
fn q(s: S) { match s { S { f: 0..=255 } => {} } }
fn main() {}
