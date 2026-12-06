// E0599: `.clone()` on a std container (by value) whose contents are not
// Clone (`Vec<R>`, `Option<R>`, `Box<R>`, `(R, u8)`), or on a `Box<dyn
// Trait>`: rustc picks `Clone::clone` for the container and reports its
// unmet bound. Through a reference, the reference itself is cloned.
#![allow(unused)]
trait Foo { fn f(&self) {} }
struct R;
fn a(y: Box<dyn Foo>) { let _z = y.clone(); }
fn b(i: Box<R>) { let _j = i.clone(); }
fn c(v: Vec<R>) { let _ = v.clone(); }
fn d(o: Option<R>) { let _ = o.clone(); }
fn j(t: (R, u8)) { let _ = t.clone(); }
fn k(a: [R; 2]) { let _ = a.clone(); }
// fine
fn l(v: &Vec<R>) { let _ = v.clone(); }
fn m(r: std::rc::Rc<R>) { let _ = r.clone(); }
fn n(v: Vec<u8>, o: Option<String>) { let _ = (v.clone(), o.clone()); }
fn o(b: Box<str>, s: Box<[u8]>, v: Vec<Box<str>>) { let _ = (b.clone(), s.clone(), v.clone()); }
fn main() {}
