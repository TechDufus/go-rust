// E0308: an assignment used as an `if` condition (`if Some(_) = x`) is
// `()`, reported at the start of the assignment; a value returned from a
// function declared `-> !` is reported at the value.
#![allow(unused)]
fn b(x: Option<u8>) { if Some(_) = x {} }
fn c(mut y: u8) { while y = 1 {} }
fn d() -> ! { return "wow"; }
fn e() -> ! { return 1; }
// fine
fn f(x: Option<u8>) { if let Some(_) = x {} }
fn g() -> ! { return panic!(); }
fn h() -> ! { loop {} }
fn i(y: u8) { if y == 1 {} }
fn main() {}
