// dead_code by reachability: an item reached only from dead items (or from
// itself) is dead; a single-segment path names its own module's item; an
// allowed item or trait keeps what it reaches live; a trait impl is live
// code only for a live self type.
#![deny(dead_code)]
struct A; // used in the signature of a live fn
fn takes(_: A) {}
struct B; // constructed only in a dead fn
fn dead1() {
    let _ = B;
}
struct C;
trait T {
    fn m(&self);
}
impl T for C {
    fn m(&self) {}
}
fn rec() {
    rec()
}
mod m {
    pub fn f() {}
    pub fn g() {}
}
#[allow(dead_code)]
fn kept() {
    helper();
}
fn helper() {}
struct Unused;
impl std::str::FromStr for Unused {
    type Err = ();
    fn from_str(_s: &str) -> Result<Self, ()> {
        Ok(Unused)
    }
}
pub mod a {
    pub trait Foo {}
    struct Private;
    impl Foo for Private {}
}
pub mod b {
    #[allow(dead_code)]
    pub trait Foo {}
    struct Private;
    impl Foo for Private {}
}
pub struct GenericFoo<T>(#[allow(dead_code)] T);
type Alias = GenericFoo<u32>;
impl Alias {
    fn bar(self) -> u8 {
        0
    }
}
pub fn pubroot() {}
fn main() {
    takes(unsafe { std::mem::zeroed() });
    let c = C;
    c.m();
    m::f();
    let _ = GenericFoo(0).bar();
}
