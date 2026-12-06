// A closure bound by an unannotated `let` whose parameter type is left to
// inference has a signature with one lifetime; passing it where a bound
// `Fn(&T)` needs every lifetime is rustc's "implementation of `Fn` is not
// general enough", at the call.
#![allow(unused)]
fn thing(x: impl FnOnce(&u32)) {}
fn thing2<F: Fn(&u32, u32) -> u32>(f: F) {}
fn thing3<F>(f: F) where F: FnMut(&str) {}
fn own(x: impl FnOnce(u32)) {}
fn a() { let f = |_| (); thing(f); }
fn b() { let f = |x, y| y; thing2(f); }
fn c() { let f = |s| { let _ = s; }; thing3(f); }
fn d() { let f = |x: _| (); thing(f); }
// fine: an annotated reference parameter, a closure written as the
// argument, a by-value bound
fn e() { let f = |_: &u32| (); thing(f); }
fn g() { thing(|_| ()); }
fn h() { let f = |_| (); own(f); }
fn i() { let f = |x: &u32, y| y; thing2(f); }
fn main() {}
