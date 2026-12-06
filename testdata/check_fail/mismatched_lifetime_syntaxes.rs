// mismatched_lifetime_syntaxes (denied here): an output lifetime elided to an
// input one, written by name on one side and not on the other, or hidden in
// a path on one side and `&`/`'_` on the other; rustc points at the first
// lifetime of the group not written by name.
#![deny(mismatched_lifetime_syntaxes)]
#![allow(dead_code)]
use std::borrow::Cow;
struct Brackets<'a>(&'a u8);
struct Comma<'a, T>(&'a T);
struct Foo;
fn ampersand<'a>(x: &'a u8) -> &u8 { x }
fn brackets<'a>(x: &'a u8) -> Brackets { Brackets(x) }
fn comma<'a>(x: &'a u8) -> Comma<u8> { Comma(x) }
fn underscore<'a>(x: &'a u8) -> &'_ u8 { x }
fn stat(x: &'static u8) -> &u8 { x }
fn cow<'a>(x: &'a str) -> Cow<str> { Cow::Borrowed(x) }
impl Foo {
    fn get(&'static self, x: &mut u8) -> &mut u8 { unimplemented!() }
    fn ok1(&self) -> &u8 { &0 }
}
// fine
fn ok2(x: &u8) -> &u8 { x }
fn ok3<'a>(x: &'a u8) -> &'a u8 { x }
fn ok4(x: &u8) -> Brackets<'_> { Brackets(x) }
fn ok5<'a>(x: &'a u8, y: &u8) -> &'a u8 { x }
fn ok6<'a>(x: &'a u8) -> u8 { *x }
fn ok7(x: &u8) -> &'_ u8 { x }
// hidden on one side, `&` on the other
fn hid(x: &u8) -> Brackets { Brackets(x) }
fn hid2(x: Brackets) -> &u8 { x.0 }
fn main() {}
