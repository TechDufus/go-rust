//~ E0282
use std::collections::HashMap;
fn gen<T>() -> T { panic!() }
fn a() { let v = Vec::new(); }
fn b() { let _ = Vec::new(); }
fn c() { let o = None; }
fn d() { let m = HashMap::new(); }
fn e() { let x = gen(); }
fn f() { let j = [None]; }
fn g() { Vec::new(); }
fn h() { gen(); }
fn first_only() { let p = Vec::new(); let q = None; }
// Fine: a later use or an annotation fixes the type.
fn ok1() { let mut v = Vec::new(); v.push(1u8); }
fn ok2() { let o: Option<u8> = None; let _ = o; }
fn ok3() -> Vec<u8> { let v = Vec::new(); v }
fn main() {}
