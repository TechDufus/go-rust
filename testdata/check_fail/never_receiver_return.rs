// E0599: a method called on an expression of type `!` (`break`, `return`,
// `todo!()`) that the traits `!` implements do not provide; E0069: a bare
// `return;` in a function whose return type is not `()`.
#![allow(unreachable_code, unused)]
fn a() { loop { break.push(1); } }
fn b() -> u8 { return.len() }
fn c() { let x = todo!().len(); }
fn g() -> i32 { if true { return; } 1 }
// fine: `!` is Clone, and `return;` in a unit function
fn d() { panic!().clone(); }
fn h() { if true { return; } }
fn main() {}
