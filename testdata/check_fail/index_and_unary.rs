// Indexing a Vec, array or slice with an integer type other than usize
// (E0277, at the index; a negated literal is rustc's "negative integers
// cannot be used to index" without a code), and `!` / unary `-` on a user
// type with no `Not` / `Neg` impl (E0600).
#![allow(dead_code, unused_variables, unused_must_use)]
use std::ops::Not;
struct S;
struct N;
impl Not for N { type Output = N; fn not(self) -> N { self } }
fn a() { let v = vec![1u8]; let _ = v[1u8]; }
fn b() { let v = [1u8; 3]; let _ = v[2i32]; }
fn c() { let v = [1u8; 3]; let _ = v[-1i32]; }
fn d(s: &[u8], i: u32) { let _ = s[i]; }
fn e() { let s = String::new(); let _ = s[1]; }
fn f() { let _ = !S; }
fn g() { let _ = -S; }
// fine
fn h(s: &[u8], i: usize) { let _ = s[i]; let _ = s[1]; let _ = &s[1..]; }
fn i() { let v = vec![1u8]; let _ = v[0]; let _ = v[i as usize]; }
fn j() { let _ = !N; let _ = !true; let _ = -1i8; let _ = !1u8; }
fn main() {}
