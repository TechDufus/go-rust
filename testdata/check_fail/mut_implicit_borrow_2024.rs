//@ edition: 2024
// From edition 2024, a `mut` binding is an error (no code) inside a pattern
// that implicitly borrows (a structural pattern matched against a
// reference); a non-Copy part bound that way is also E0507.
#![allow(dead_code, unused_variables, unused_mut, unused_assignments)]
fn a(p: &(u8, u8)) { let (mut x, _) = p; }
fn b(v: &Vec<(i32, i32)>) { for (mut x, y) in v {} }
fn c(o: &Option<u32>) { match o { Some(mut n) => {} None => {} } }
fn d(p: &(String, u8)) { let (mut s, _) = p; }
// fine: `mut` where the default binding mode is move
fn e(p: (u8, u8)) { let (mut x, _) = p; x += 1; }
fn f(p: &(u8, u8)) { let &(mut x, _) = p; x += 1; }
fn g(p: &(u8, u8)) { let (x, y) = p; }
fn main() {}
