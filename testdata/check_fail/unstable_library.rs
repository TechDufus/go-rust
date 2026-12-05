//~ E0658
// Unstable std items, attributes and macros used without `#![feature]`.
use std::future::AsyncDrop;
use std::marker::ConstParamTy_;
use std::intrinsics;
use std::mem::DropGuard;
use std::clone::UseCloned;
use std::mem::TransmuteFrom;
#[bench]
fn b() {}
#[test_case]
fn tc() {}
// fine: stable items std re-exports through the unstable `intrinsics` module
#[allow(unused_imports)]
use std::intrinsics::{copy, copy_nonoverlapping};
fn main() {
    let x = 1u8;
    let _ = unsafe { std::intrinsics::unchecked_add(x, x) };
    let f = || ();
    Fn::call(&f, ());
    f.call(());
    trace_macros!(true);
    // fine: calling the closure, stable mem items
    f();
    let _ = std::mem::size_of::<u8>();
    let _ = Wrapper.call();
}
// fine: a user method named `call`
struct Wrapper;
impl Wrapper {
    fn call(&self) {}
}
