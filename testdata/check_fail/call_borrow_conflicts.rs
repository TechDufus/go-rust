// E0502: a `&mut self` method whose argument is a shared borrow of the same
// receiver (`self.foo(self.bar())`, `v.extend(v.iter())`), reported at the
// receiver; and the same `&mut` local passed to both a `&mut` and a `&`
// parameter (`borrow2(x, x)`), reported at the call.
#![allow(dead_code, unused_variables, unused_mut)]
struct S { v: Vec<u8> }
impl S {
    fn foo(&mut self, x: &u8) {}
    fn bar(&self) -> &u8 { &self.v[0] }
    fn baz(&self) -> u8 { self.v[0] }
    fn a(&mut self) { self.foo(self.bar()); }
    fn f(&mut self) { let x = self.baz(); self.foo(&x); self.foo(&self.baz()); }
}
fn borrow2(a: &mut u8, b: &u8) {}
fn b(x: &mut u8) { borrow2(x, x); }
fn c(mut v: Vec<u8>) { v.extend(v.iter()); }
// fine
fn g() { let mut v = vec![1]; v.push(v.len()); let first = v[0]; v.push(first); }
fn h(x: &mut u8) { let y = *x; borrow2(x, &y); }
fn i(mut v: Vec<u8>) { let w: Vec<u8> = v.iter().copied().collect(); v.extend(w.iter()); }
fn main() {}
