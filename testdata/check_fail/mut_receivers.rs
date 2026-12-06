// E0596: a `&mut self` method called through a `&` reference to a trait
// object, on a `Box` bound without `mut`, or on a `&mut` field reached
// through a `&` reference (which stays shared).
#![allow(dead_code, unused_variables)]
struct F<'a> { s: &'a String, m: &'a mut String }
trait T { fn bm(&mut self); fn b(&self); }
struct Z;
impl Z { fn modify(&mut self) {} }
fn a(x: &dyn T) { x.bm(); }
fn b(a: Box<Z>) { a.modify(); }
fn c(f: &F) { f.m.push('x'); }
fn d(f: &&mut String) { f.push('x'); }
fn e(b: &Box<Z>) { b.modify(); }
// fine
fn g(x: &mut dyn T) { x.bm(); x.b(); }
fn h(x: &dyn T) { x.b(); }
fn i(mut a: Box<Z>) { a.modify(); }
fn j(f: F) { f.m.push('x'); let _ = f.s.len(); }
fn k(f: &mut F) { f.m.push('x'); }
fn l(b: &mut Box<Z>) { b.modify(); }
fn main() {}
