// Region errors at `let` type annotations ("lifetime may not live long
// enough", reported at the annotation): a value whose regions do not fit
// the annotated type under each lifetime's variance, and a reborrow of a
// field through `&mut self` annotated `&'static mut`.
#![allow(dead_code, unused_variables)]
use std::cell::Cell;
struct Co<'a> { f: &'a isize }
struct Contra<'a> { f: fn(&'a isize) }
struct Inv<'a> { f: &'a mut &'a isize }
struct Celled<'a> { x: Cell<Option<&'a isize>> }
fn a<'short, 'long>(c: Co<'short>, _w: Option<&'short &'long ()>) { let _: Co<'long> = c; }
fn b<'short, 'long>(c: Contra<'long>, _w: Option<&'short &'long ()>) { let _: Contra<'short> = c; }
fn c<'b>(c: Inv<'b>) { let _: Inv<'static> = c; }
fn d<'short, 'long>(c: Celled<'short>, _w: Option<&'short &'long ()>) { let _: Celled<'long> = c; }
struct Dog { cats: usize }
impl Dog {
    fn e(&mut self) { let p: &'static mut usize = &mut self.cats; *p += 1; }
    // fine
    fn f(&mut self) { let p: &mut usize = &mut self.cats; *p += 1; }
}
// fine
fn g<'short, 'long>(c: Co<'long>, _w: Option<&'short &'long ()>) { let _: Co<'short> = c; }
fn h<'short, 'long>(c: Contra<'short>, _w: Option<&'short &'long ()>) { let _: Contra<'long> = c; }
fn i<'b>(c: Inv<'b>) { let _: Inv<'b> = c; }
fn j<'a>(x: &'a u8) { let y: &u8 = x; }
fn main() {}
