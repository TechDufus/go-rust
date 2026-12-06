// E0716: a temporary dropped while still borrowed: one borrowed by a call
// argument whose result is kept (also through `&*call(..)`, a `ref` binding of
// `*call(..)`, `&ref x`, a capitalized function name), and a non-promotable
// temporary given to a `&'static` or `T: 'static` parameter, directly or
// through a `let` that extended it.
#![allow(dead_code, unused_variables, non_snake_case, path_statements)]
struct A { bits: u64 }
fn AddFlags(bits: u64) -> A { A { bits } }
fn arg(x: &A) -> &A { x }
fn id<T>(x: T) -> T { x }
fn st(_: &'static u32) {}
fn bound<T: 'static>(_: T) {}
fn unpromotable<T>(t: T) -> T { t }
fn a() { let x1 = arg(&AddFlags(1)); x1; }
fn b() { let x3 = &*arg(&AddFlags(1)); x3; }
fn c() { let ref x4 = *arg(&AddFlags(1)); x4; }
fn d() { let &ref x5 = arg(&AddFlags(1)); x5; }
fn e() { st(&unpromotable(5u32)); }
fn f() { let x = &id(3); bound(x); }
// fine
fn g() { let x = &AddFlags(1); x; }
fn h() { st(&5); }
fn i() { let x = &3; bound(x); }
fn j() { let x = arg(&AddFlags(1)).bits; x; }
fn k() { let ref x = *arg(&A { bits: 1 }); x; }
fn l() { let x = &id(3); let _y = *x + 1; }
fn m() { bound(&7u8); }
fn main() {}
