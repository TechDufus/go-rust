// E0515: a function returning a reference cannot return one to its own
// data: a local or by-value parameter (also through an owned Box, `&*v`, or
// into an owned Vec, String or Box's contents, `&v[..]`), or a temporary
// rustc does not promote (`&T { s }`); also when the returned type is a
// projection gorust cannot resolve (`&'y <T<'z> as Tr>::Out`).
#![allow(dead_code, unused_variables)]
struct T<'a> { s: &'a String }
trait Tr { type Out; }
impl<'b> Tr for T<'b> { type Out = T<'b>; }
fn a<'a>(s: &'a String) -> &'a T<'a> { &T { s } }
fn b<'a>(s: &'a String) -> &'a T<'a> { let x = T { s }; &x }
fn c<'y, 'z>(_s: &'y T<'z>) -> &'y <T<'z> as Tr>::Out { let x = T { s: _s.s }; &x }
fn d<'a>(s: &'a String) -> &'a T<'a> { return &T { s }; }
fn e(v: Box<String>) -> &'static String { &*v }
fn f(v: Vec<u8>) -> &'static [u8] { &v[..] }
fn g() -> &'static u8 { let x = 3; &x }
fn h(v: Box<String>) -> &'static String { let w = v; &*w }
fn i(v: Box<String>) -> &'static str { &v[..] }
// fine: promotable constants, data behind a reference parameter, and
// a Box holding a reference
fn j() -> &'static u8 { &3 }
fn k() -> &'static [u8] { &[1, 2] }
fn l<'a>(s: &'a T<'a>) -> &'a String { &s.s }
fn m<'a>(v: &'a Vec<u8>) -> &'a [u8] { &v[..] }
fn n<'a>(b: &'a Box<String>) -> &'a String { &*b }
fn o(v: Box<&'static str>) -> &'static str { &v[..] }
fn main() {}
