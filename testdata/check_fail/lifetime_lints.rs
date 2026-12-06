// single_use_lifetimes and unused_lifetimes (where denied): a lifetime
// parameter of a fn or impl used once where `'_`/elision could replace it, or
// never used. Not linted: uses after `dyn`/`impl`/`Fn`, lifetimes declared
// with bounds (`'b: 'a`), uses in the bounds of generic parameters, and
// lifetimes used more than once (also in the body).
#![deny(single_use_lifetimes, unused_lifetimes)]
#![allow(dead_code, unused_variables)]
use std::fmt::Arguments;
struct Foo<'f> { data: &'f u32 }
fn a<'a>(x: &'a u32) {}
fn b<'a>() -> &'a u32 { &0 }
fn c<'a, T: 'a>(x: T) {}
fn d<'a>(x: Box<dyn Fn(&'a u8)>) {}
fn e<'a>(x: impl Iterator<Item = &'a u8>) {}
fn f<'a>(x: Foo<'a>) {}
fn g<'a>(x: &'a u32) -> &'a u32 { x }
fn h<'a>(x: &u32) {}
fn i<'a>(x: &'a u32) { let y: &'a u32 = x; }
fn j<'a, 'b: 'a>(x: &'b u32) {}
trait Tr<'a> { fn m(&self); }
impl<'a> Foo<'a> { fn n(&self) {} }
impl<'a> Foo<'a> { fn o(&self) -> &'a u32 { self.data } }
impl<'a> Tr<'a> for Foo<'_> { fn m(&self) {} }
fn k<'a>(x: &'a mut u32) {}
struct In<'h>(&'h u8);
impl<'h> From<&'h u8> for In<'h> { fn from(x: &'h u8) -> Self { In(x) } }
fn is_match<'h, I: Into<In<'h>>>(input: I) -> bool { true }
fn probe_fmt<'a>(source: Arguments<'a>) {}
trait Visitor<'de> {}
struct V;
impl<'de> Visitor<'de> for V {}
struct Mut<'a, T>(&'a mut T);
impl<'a, T> Mut<'a, T> {
    fn read(self) -> u8 { 0 }
}
fn sub<'a>(strs: &Foo<'a>) -> u8 { 0 }
// the `for` of a trait impl is not a `for<..>` binder
struct W<'w>(&'w u8);
impl<'w> std::fmt::Debug for W<'w> {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result { Ok(()) }
}
fn hr(_: &dyn for<'x> Fn(&'x u8)) {}
fn main() {}
