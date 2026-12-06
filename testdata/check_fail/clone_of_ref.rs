// E0308: `r.clone()` on a shared reference `&X` to a type without Clone
// calls `Clone for &X` and gives `&X`, not X: a user type without a Clone
// derive or impl, a type parameter without a Clone bound, a slice, or a
// `#[derive(Clone)]` type whose type argument lacks Clone.
#![allow(dead_code, unused_variables)]
use std::rc::Rc;
struct NotClone;
#[derive(Clone)]
struct Yes;
#[derive(Clone)]
struct ContainsRc<T> { value: Rc<T> }
struct Manual<T>(T);
impl<T> Clone for Manual<T> { fn clone(&self) -> Self { panic!() } }
fn a(nc: &NotClone) -> NotClone { nc.clone() }
fn b<T>(t: &T) -> T { t.clone() }
fn c(r: &[i32]) { let v: Vec<i32> = r.clone(); }
fn d(m: &NotClone) { let n: NotClone = m.clone(); }
fn e<T>(x: &ContainsRc<T>) -> ContainsRc<T> { x.clone() }
fn f<T>(t: &T) { let x: T = t.clone(); }
// fine
fn g(y: &Yes) -> Yes { y.clone() }
fn h<T: Clone>(t: &T) -> T { t.clone() }
fn i(r: &[i32]) { let w: &[i32] = r.clone(); }
fn j(nc: &NotClone) -> &NotClone { nc.clone() }
fn k(v: &Vec<u8>) -> Vec<u8> { v.clone() }
fn l<T: Clone>(x: &ContainsRc<T>) -> ContainsRc<T> { x.clone() }
fn m<T>(x: &Manual<T>) -> Manual<T> { x.clone() }
fn n<T: Copy>(t: &T) -> T { t.clone() }
// a user method named clone (here an inherent one, in another module's
// scope) is left alone
mod own {
    pub struct C;
    impl C { pub fn clone(&self) -> C { C } }
    pub fn o(c: &C) -> C { c.clone() }
}
fn main() {}
