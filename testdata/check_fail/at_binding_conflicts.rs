// Bindings after `@`: a by-value `name @ sub` of a non-Copy value moves it
// before sub binds, so a by-value non-Copy binding in sub is E0382 (use of a
// moved or partially moved value) and a `ref` one a borrow of a moved value;
// `ref name @ sub` borrows it, so a by-value non-Copy binding in sub moves out
// of the borrow and a `ref` one of the other mutability conflicts. rustc
// reports them at the pattern (the coded one only in reachable code).
#![allow(dead_code, unused_variables, unused_mut, unreachable_code)]
struct U;
struct NC<A, B>(A, B);
#[derive(Clone, Copy)] struct C;
struct A(Box<u8>);
fn a() { let a @ b = U; }
fn b() { let a @ (b, c) = (U, U); }
fn c() { let ref a @ b = U; }
fn d() { let a @ ref b = U; }
fn e() { let a @ NC(b, c) = NC(C, U); }
fn f(a @ A(u): A) {}
fn g() { let ref mut a @ ref b = U; }
fn h() { let ref a @ ref mut b = U; }
fn i() { let ref mut a @ ref mut b = U; }
fn j() { let a @ NC(b, c @ NC(d, e)) = NC(C, NC(C, C)); }
// fine: Copy values, shared borrows on both sides, no bindings after `@`,
// and the move in unreachable code
fn k() { let a @ b = C; }
fn l() { let a @ NC(b, c) = NC(C, C); }
fn m() { let ref a @ ref b = U; }
fn n() { let a @ (_, _) = (U, U); }
fn o() { return; let a @ (b, c) = (U, U); }
fn main() {}
