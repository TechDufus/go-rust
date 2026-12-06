// Feature gates (E0658): unstable cfg predicates also on items they strip
// (and on the crate), `macro` items, specialization's `default` items and
// impls, and extern fns linked to LLVM intrinsics.
#![cfg(not(target(os = "does_not_exist")))]
#![allow(unused_macros, unexpected_cfgs)]
#[cfg(relocation_model = "pic")]
fn _foo() {}
#[cfg(target_object_format = "elf")]
fn _bar() {}
macro m() {}
trait Tr {
    type Ty;
    const CT: ();
    fn f(&self);
}
impl<T> Tr for T {
    default type Ty = ();
    default const CT: () = ();
    default fn f(&self) {}
}
trait Other {
    fn g();
}
default impl<T> Other for T {
    fn g() {}
}
extern "C" {
    #[link_name = "llvm.sqrt.f32"]
    fn sqrt(x: f32) -> f32;
}
// fine: stable cfgs on stripped items, `default` as a name, macro_rules!,
// an ordinary link_name
#[cfg(target_os = "does_not_exist")]
fn _baz() {}
#[cfg(all(unix, not(target_os = "does_not_exist")))]
fn _qux() {}
macro_rules! ok {
    () => {};
}
extern "C" {
    #[link_name = "abs"]
    fn my_abs(x: i32) -> i32;
}
fn main() {
    let default = 1;
    let _ = default;
    ok!();
}
// gated after cfg-stripping: `macro` and `default` in cfg-off code are
// fine, while coroutine syntax is gated while parsing, even there
#[cfg(any())]
macro off() {}
#[cfg(any())]
impl<T> Other for Vec<T> {
    default fn g() {}
}
#[cfg(any())]
fn coroutine_off() {
    let _ = static || {};
}
