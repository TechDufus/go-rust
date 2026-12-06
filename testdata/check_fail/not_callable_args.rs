// E0277: a value that is certainly not callable (an integer, a user struct)
// passed where an Fn-trait bound requires a closure: a generic or
// `impl Fn` parameter of a user function, or a std method's closure
// parameter (`Option::or_else`).
#![allow(dead_code, unused_variables)]
struct Bar;
fn call<F: FnOnce()>(f: F) { f() }
fn take_fn(f: impl Fn(u8) -> u8) {}
fn call_where<F>(f: F) where F: FnMut() {}
fn a() { let x = Some(1); let _ = x.or_else(4); }
fn b() { call(4); }
fn c() { call(Bar); }
fn d() { take_fn(5u8); }
fn e() { call_where(Bar); }
fn f() { let x: Option<u8> = None; let _ = x.map(Bar); }
// fine
fn g() { call(|| ()); call(main); }
fn h<F: Fn()>(f: F) { call(&f); }
fn i() { let x = Some(1); let _ = x.or_else(|| None); }
fn j() { take_fn(|x| x); take_fn(u8::wrapping_neg); }
fn k() { let x: Option<u8> = None; let _ = x.map(u8::from); }
fn main() {}
