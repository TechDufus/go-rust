// Macros and attributes that are not in scope: a `macro_rules!` macro used
// before its definition (textual scope), an undefined macro (no code), a
// qualified one (E0433 at its name), an unknown attribute (also inside
// cfg_attr, at its own name), and `#[main]`, which no longer exists.
#![allow(unused_macros, dead_code)]
fn a() { something_later!(); }
macro_rules! something_later { () => {} }
fn b() { nope!(); }
#[main] fn c() {}
#[unknown] struct D;
#[cfg_attr(true, unknown2)] struct E;
mod m { pub fn f() { super::later2!(); } }
// fine
macro_rules! early { () => {} }
fn d() { early!(); something_later!(); println!(); let _ = vec![1]; }
#[macro_export] macro_rules! exported { () => {} }
fn e() { crate::exported!(); exp_later!(); }
#[macro_export] macro_rules! exp_later { () => {} }
macro_rules! outer { () => { inner!() } }
macro_rules! inner { () => {} }
fn g() { outer!(); }
fn h() {
    macro_rules! local { () => {} }
    local!();
}
#[cfg(any())]
fn i() { never_defined_later!(); }
macro_rules! never_defined_later { () => {} }
fn j() { reexported!(); }
macro_rules! reexported { () => {} }
pub(crate) use reexported;
fn main() {}
