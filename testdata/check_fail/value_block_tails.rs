// E0597: the value of a used block (also each branch of a used `if`/`match`,
// a block nested as the tail, a `match` scrutinee) cannot borrow the
// block's own locals, also inside a range, tuple or array.
#![allow(unused)]
fn a() { let r = { let a = 42; let b = 42; &a..&b }; }
fn b(o: Option<i32>) { let _ = if let Some(s) = &o { s } else { let a = 0; &a }; }
fn c(n: u8) { let r = match n { 0 => { let v = 1; &v } _ => &2 }; }
fn d() { let r = { let a = 1; let b = 2; (&a, &b) }; }
fn e() { let r = { let x = 1; { let y = 2; &y } }; }
fn f(n: bool) { let r = { if n { let z = 3; [&z] } else { [&4] } }; }
// fine
fn g(o: Option<i32>) -> i32 { let r = if let Some(s) = &o { *s } else { let a = 0; a }; r }
fn h() { let a = 1; let r = { let b = 2; (&a, b) }; }
fn i(n: bool) { if n { let z = 3; &z; } else { let q = 1; &q; } }
fn j(n: u8) { match { let a = 1; &a } { _ => {} } }
fn main() {}
