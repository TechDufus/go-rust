// E0506: a field reached through a user `Deref` impl (`&c.tf`, where `tf` is
// a field of the target) borrows the whole base, so assigning to any field of
// the base while that borrow is live is an error, as for the base's own fields.
// So does a reference returned by a `&self` method called through `c: &mut C`
// (a reborrow of `*c`), also a method of the Deref target, and a field of it.
#![allow(dead_code, unused_variables, path_statements)]
use std::ops::Deref;
struct T { tf: bool }
impl T { fn get(&self) -> &bool { &self.tf } }
struct C { target: T, cf: bool, other: bool }
impl Deref for C { type Target = T; fn deref(&self) -> &T { &self.target } }
impl C { fn own(&self) -> &T { &self.target } fn val(&self) -> bool { self.cf } }
fn m1(c: &mut C) { let first = c.own(); c.cf = true; first; }
fn m2(c: &mut C) { let first = &c.deref().tf; c.cf = true; first; }
fn m3(c: &mut C) { let first = c.get(); c.cf = true; first; }
fn a(c: &mut C) { let first = &c.cf; c.cf = true; first; }
fn b(c: &mut C) { let first = &c.tf; c.cf = true; first; }
fn d(mut c: C) { let first = &c.tf; c.other = true; first; }
impl C {
    fn m(&mut self) { let first = &self.tf; self.cf = true; first; }
}
// fine: a copy, a disjoint own field, a borrow that ends first
fn e(c: &mut C) { let first = c.tf; c.cf = true; first; }
fn f(c: &mut C) { let first = &c.other; c.cf = true; first; }
fn g(c: &mut C) { let first = &c.tf; first; c.cf = true; }
fn h(mut c: C) { let first = &c.target.tf; c.cf = true; first; }
fn i(c: &mut C) { let first = c.val(); c.cf = true; first; }
fn j(c: &mut C) { let first = c.own(); first; c.cf = true; }
fn main() {}
