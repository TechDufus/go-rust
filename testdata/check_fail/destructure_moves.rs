// E0382: a destructuring `let` moves the non-Copy parts it binds by value
// (tuple and struct fields, array elements by constant index, `rest @ ..`
// their range); a later use of the whole value, or a binding of a moved part,
// is a use of a moved value. Moving a union field moves the whole union, and
// assigning any field of it initializes it again.
#![allow(unused_variables, dead_code, unused_assignments)]
use std::mem::ManuallyDrop;
struct NC;
struct P { a: NC, b: NC }
union U { a: ManuallyDrop<String>, b: ManuallyDrop<String> }
fn a(t: (NC, NC)) { let (x, _) = t; let z = t; }
fn b(a: [NC; 3]) { let [x, ..] = a; let z = a; }
fn c(a: [NC; 3]) { let [x, ..] = a; let [y, ..] = a; }
fn d(a: [NC; 3]) { let [.., x] = a; let [.., ref y] = a; }
fn e(a: [NC; 3]) { let [x, y @ ..] = a; let [.., z] = a; }
fn f(p: P) { let P { a, .. } = p; let P { a: c, .. } = p; }
fn g(u: U) { unsafe { let x = u.a; let y = u.b; } }
fn h(u: U) { unsafe { let x = u.a; let y = &u.b; } }
fn i(u: U) { unsafe { let x = u.a; drop(u); } }
// fine
fn j(a: [NC; 3]) { let [x, ..] = a; let [_, y, ..] = a; }
fn k(a: [NC; 3]) { let [x, ..] = a; let [.., z] = a; }
fn l(a: [u8; 3]) { let [x, ..] = a; let z = a; }
fn m(a: [NC; 3]) { let [ref x, ..] = a; let z = a; }
fn n(p: P) { let P { a, .. } = p; let P { b, .. } = p; }
fn o(t: (NC, u8)) { let (_, n) = t; let z = t; }
fn q(mut u: U) { unsafe { let x = u.a; u.b = ManuallyDrop::new(String::new()); let y = u.a; } }
fn main() {}
