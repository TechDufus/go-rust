// E0507: indexing yields a place behind a reference, so a non-Copy value
// cannot be moved out of it: a Vec or slice element (also destructured by
// value), a std map's value, or a user type's `Index::Output`; nor out of an
// Rc by a `self` method reached through it (`Rc::new(v).into_iter()`).
#![allow(dead_code, unused_variables)]
use std::rc::Rc;
use std::ops::Index;
use std::collections::HashMap;
struct MyVec<T>(Vec<T>);
impl<T> Index<usize> for MyVec<T> { type Output = T; fn index(&self, i: usize) -> &T { &self.0[i] } }
struct S(Vec<String>);
impl Index<usize> for S { type Output = String; fn index(&self, i: usize) -> &String { &self.0[i] } }
fn a(x: Vec<(String, String)>) { let (a, b) = x[0]; }
fn b(v: MyVec<Box<i32>>) { let bad = v[0]; }
fn c() { let _x = Rc::new(vec![1, 2]).into_iter(); }
fn d(v: Vec<String>) { let s = v[0]; }
fn e(v: S) { let bad = v[0]; }
fn f(m: HashMap<u8, String>) { let s = m[&1]; }
// fine: borrows, Copy values, clones, `ref` bindings, methods by reference
fn g(x: Vec<(String, String)>) { let (ref a, ref b) = x[0]; }
fn h(v: MyVec<i32>) { let ok = v[0]; }
fn i() { let _x = Rc::new(vec![1, 2]).iter().count(); }
fn j(v: Vec<String>) { let s = &v[0]; let n = v[0].len(); }
fn k(v: S) { let n = v[0].len(); let r = &v[0]; let s = v[0].clone(); }
fn l(m: HashMap<u8, u8>) { let s = m[&1]; }
fn m(x: Vec<(u8, String)>) { let (a, _) = x[0]; }
fn n(r: Rc<String>) { let s = r.clone(); let t = r.to_string(); }
fn main() {}
