// E0282: a binding or expression statement whose type nothing fixes, also a
// call or struct literal whose inputs are themselves generic unit values
// (`B(PhantomData)`, `S { o: &None }`); and a binding of unknown type whose
// first use is a field access, index or method call
// (`let x = Default::default(); x.0;`), whatever later uses fix.
#![allow(unused)]
use std::marker::PhantomData;
struct B<T>(PhantomData<T>);
struct S<'a, T> { o: &'a Option<T> }
trait X<T> { fn dummy(&self) {} }
struct F;
impl X<isize> for F {}
struct D<T> { f: Box<dyn X<T>> }
fn a() { let foo = B(PhantomData); }
fn b() { S { o: &None }; }
fn c() { let mut x = Default::default(); x.0; x = (1,); }
fn d() { let mut x = Default::default(); x[0]; x = [1]; }
fn e() { let mut x = Default::default(); x.len(); x = vec![1u8]; }
// fine
fn g() { let mut x = Vec::new(); x.push(1u8); x.len(); }
fn h() { let x: (u8,) = Default::default(); x.0; }
fn i() { let x = Default::default(); let y: (u8,) = x; y.0; }
fn j() { D { f: Box::new(F) }; let b: B<u8> = B(PhantomData); }
struct Q { x: u8 }
fn zeroed() -> Q { Q { x: 0 } }
fn k() { let mut s = zeroed(); s.x = 1; }
fn main() {}
