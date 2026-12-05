// Temporaries of a block tail expression live past the block's locals (before
// edition 2024): a RefCell guard or a Drop value borrowing a local is E0597.
use std::cell::RefCell;
#[derive(Debug)]
struct D<T: std::fmt::Debug>(T);
impl<T: std::fmt::Debug> Drop for D<T> {
    fn drop(&mut self) {}
}
impl<T: std::fmt::Debug> D<T> {
    fn end(&self) -> usize { 0 }
    fn take(self) -> usize { 0 }
}
struct P<T>(T);
impl<T> P<T> {
    fn end(&self) -> usize { 0 }
}
fn f() -> usize {
    let c = RefCell::new("..");
    c.borrow().len()
}
fn g() -> usize {
    let t = 1u8;
    D(&t).end()
}
fn h() -> i32 {
    let b = {
        let a = Box::new(RefCell::new(4));
        *a.borrow() + 1
    };
    b
}
// fine
fn param(c: RefCell<&str>) -> usize { c.borrow().len() }
fn bound() -> usize {
    let c = RefCell::new("..");
    let n = c.borrow().len();
    n
}
fn no_drop() -> usize {
    let t = 1u8;
    P(&t).end()
}
fn by_value() -> usize {
    let t = 1u8;
    D(&t).take()
}
fn outer_local() -> usize {
    let c = RefCell::new("..");
    let n = { c.borrow().len() };
    n
}
fn main() {
    let _ = (f(), g(), h(), param(RefCell::new("")), bound(), no_drop(), by_value(), outer_local());
}
fn full_path() -> usize {
    let c = std::cell::RefCell::new("..");
    c.borrow().len()
}
