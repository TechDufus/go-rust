// A closure parameter typed `&T` with an elided lifetime (written so in a
// `let` initializer, or given by the callee's bound `F: Fn(&T) -> B`) gets a
// fresh lifetime on each call, so the closure cannot return a borrow of it:
// rustc reports "lifetime may not live long enough" at the returned value.
#![allow(unused)]
struct S;
impl S {
    fn f<B, F>(&self, _: F) where F: FnOnce(&i32) -> B {}
    fn g<F>(&self, _: F) where F: FnOnce(&i32) -> &i32 {}
}
fn a() { let f = |x: &i32| -> &i32 { x }; }
fn b() { let g = |x: &i32| { x }; }
fn c() { let g = |x: &i32| x; }
fn d() { S.f(|p| p) }
fn e() { let g = |x: &i32| (x, 1); }
fn h() { let g = |x: &str| &x[1..]; }
// fine: no borrow of the parameter, a tied return type, an inferred or
// annotated signature, or an explicit lifetime
fn i() { let g = |x: &i32| -> i32 { *x }; }
fn j() { let g = |x: &i32| x.clone(); }
fn k() { S.g(|p| p) }
fn l() { let g = |x| x; g(&3); }
fn m() { S.f(|p| *p) }
fn n() { let g = |x: &i32, y: i32| y; }
fn o() { let g: fn(&i32) -> &i32 = |x| x; }
fn p() { let g = |x: &'static i32| x; }
fn main() {}
