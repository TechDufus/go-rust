// E0658: more unstable library items (std::ops::FnPtr, std::field, std::from,
// CoercePointee, core::io, reported at the `io` module segment), derives,
// Fn trait methods called by name on a type parameter, `log_syntax!` inside
// a std macro's arguments, `#[may_dangle]`, the "llvm-intrinsic" ABI and the
// internal `pattern_complexity_limit` attribute.
#![pattern_complexity_limit = "42"]
#![allow(dead_code, unused_imports)]
use std::ops::FnPtr;
use std::field::FieldRepresentingType;
use std::from::From;
use std::marker::CoercePointee;
use core::io::ErrorKind as CoreKind;
#[derive(From)]
struct Foo(u32);
struct Pt<A>(A);
unsafe impl<#[may_dangle] A> Drop for Pt<A> {
    fn drop(&mut self) {}
}
extern "llvm-intrinsic" fn intr() {}
fn call<F: Fn()>(f: F) {
    f.call(());
    f.call_once(());
}
fn log() {
    println!("{:?}", log_syntax!());
}
// fine: std's stable io module, a user trait's `call`, calling F directly
use std::io::ErrorKind;
trait Tr { fn call(&self, x: ()); }
fn user<F: Tr>(f: F) { f.call(()); }
fn direct<F: Fn()>(f: F) { f(); }
// Unnamed enum variants are gated; `_` is not a field name.
#[repr(u8)]
enum Un {
    X = 0,
    _ = 1,
}
#[cfg(false)]
struct NoName {
    _: i32,
}
fn main() {}
