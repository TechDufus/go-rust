// E0499: destructuring a local by parts (`let`, `match`, `if let`) borrows
// only the parts its bindings name, reported at the binding; two closures
// capturing a local mutably conflict, also through a function returning its
// argument's type (`fn to_fn_mut<F>(f: F) -> F`) and through a closure
// nested in the second one (reported at the outer closure).
#![allow(dead_code, unused_variables, unused_mut, unused_assignments)]
fn to_fn_mut<F: FnMut()>(f: F) -> F { f }
fn set(x: &mut u8) { *x = 1; }
fn a() { let mut x = 3; let c1 = to_fn_mut(|| x = 4); let c2 = to_fn_mut(|| x = 5); drop(c1); }
fn b() { let mut x = 3; let mut c1 = || x = 4; let mut c2 = || x = 5; c1(); }
fn c() { let mut y = (1u8, 2u8); let a = &mut y.0; let (ref mut b, _) = y; *a = 1; }
fn d() { let mut y = (1u8, 2u8); let a = &mut y.0; match y { (ref mut b, _) => { *b = 1; } } *a = 1; }
fn e() { let mut v = vec![1]; let mut c = || v.push(2); v.push(3); c(); }
fn f() { let mut x = 3u8; let c1 = to_fn_mut(|| x = 5); let c2 = to_fn_mut(|| { let _y = to_fn_mut(|| set(&mut x)); }); drop(c1); }
struct P { a: u8, b: u8 }
fn g() { let mut p = P { a: 1, b: 2 }; let r = &mut p.a; let P { a: ref mut s, .. } = p; *r = 1; }
// fine: closures used one after the other, and other parts of the local
fn h() { let mut x = 3; let mut c1 = || x = 4; c1(); let mut c2 = || x = 5; c2(); }
fn i() { let mut y = (1u8, 2u8); let a = &mut y.0; let (_, ref mut b) = y; *a = 1; *b = 2; }
fn j() { let mut y = (1u8, 2u8); let a = &mut y.0; match y { (_, ref mut b) => { *b = 1; } } *a = 1; }
fn k() { let mut y = (1u8, 2u8); let a = &mut y.0; match y { (_, b) => {} } *a = 1; }
fn l() { let mut y = (1u8, 2u8); let a = &mut y.0; if let (_, ref mut b) = y {} *a = 1; }
fn m() { let mut p = P { a: 1, b: 2 }; let r = &mut p.a; let P { b, .. } = p; *r = b; }
fn main() {}
