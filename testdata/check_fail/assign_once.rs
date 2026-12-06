// E0384: an immutable `let x;` assigned where an earlier assignment may have
// run: twice on one path, also through `+=`, or in a loop body that can run
// again after assigning it (where it ends normally or at `continue`).
// Borrow-check errors of one body are reported together (E0381 and E0384
// below), but not in a body with a type error.
#![allow(unused_assignments, unused_variables, unreachable_code)]
fn c() -> bool { true }
fn it() -> Option<i32> { None }
fn a() { let v: i32; v = 1; println!("{v}"); v = 2; }
fn b() { let v: i32; v = 2; v += 1; }
fn d() { let x: i32; if c() { x = 1; } else { x = 2; x = 3; } }
fn e() { let x: i32; loop { if c() { x = 1; } else { x = 2; } } }
fn f(n: Vec<i32>) { let x: i32; for _ in n { x = 1; } }
fn g() { let x: i32; while c() { if c() { x = 1; continue; } break; } }
fn h() { let x: i32; loop { if c() { break; } x = 1; } println!("{x}"); }
// fine: one assignment per path and iteration
fn i1() { let x: i32; if c() { x = 1; } else { x = 2; } println!("{x}"); }
fn i2() { let x: i32; match c() { true => x = 1, false => x = 2 } println!("{x}"); }
fn i3() { let x: i32; loop { x = 1; break; } println!("{x}"); }
fn i4() { let x: i32; loop { match it() { Some(v) => { x = v; break; } None => return } } println!("{x}"); }
fn i5() { let start: i32; loop { match it() { Some(1) => (), Some(i) => { start = i; break; } _ => return } } println!("{start}"); }
fn i6() { loop { let x: i32; x = 1; println!("{x}"); } }
fn i7() { let x: i32; if c() { x = 1; return; } x = 2; println!("{x}"); }
fn i8() { let mut x: i32; x = 1; x = 2; println!("{x}"); }
fn main() {}
