//@ edition: 2024
// Only unsafe attributes (no_mangle, export_name, link_section, ...) may be
// written `#[unsafe(..)]` (also inside cfg_attr, on statements and inner
// attributes; not checked in cfg-stripped items or macro definitions), and
// in edition 2024 they must be.
#![allow(unused)]
#[unsafe(repr(C))]
struct A;
#[unsafe(no_mangle)]
fn ok1() {}
#[unsafe(export_name = "x")]
fn ok2() {}
#[unsafe(link_section = ".text")]
fn ok3() {}
#[unsafe(inline)]
fn b() {}
#[cfg(false)]
#[unsafe(derive(Debug))]
struct C;
#[unsafe(diagnostic::on_unimplemented(message = "x"))]
trait T {}
macro_rules! m { () => { #[unsafe(cold)] fn mm() {} } }
mod inner {
    #![unsafe(allow(unused))]
}
#[cfg_attr(true, unsafe(no_mangle))]
fn ok4() {}
#[cfg_attr(true, unsafe(inline))]
fn d() {}
#[no_mangle]
fn e() {}
#[unsafe(cfg(true))]
fn f() {}
fn main() {
    #[unsafe(allow(unused))]
    let x = 1;
}
