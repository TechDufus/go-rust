// Foreign functions cannot have a body, `const` or `async`, or a safety
// qualifier in a block not written `unsafe extern`; a `self` parameter is
// only allowed in associated functions (not in foreign or free ones).
#![allow(unused)]
extern "C" {
    fn a(&mut self);
    async fn b();
    fn c() {}
    fn ok(x: i32);
    const fn d();
    unsafe fn e();
}
unsafe extern "C" {
    safe fn ok2();
    unsafe fn ok3(x: u8);
}
fn f(self) {}
fn g(&self, x: i32) {}
struct S;
impl S {
    fn ok(self) {}
}
trait T {
    fn ok(&self);
}
fn main() {}
