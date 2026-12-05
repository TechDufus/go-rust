//~ E0596
// Mutable borrows of places that are not mutable: parameters, match
// bindings, `ref mut` on a non-mut scrutinee, data in an `Rc`, `&mut self`
// methods through `&` fields and references, FnMut closures not bound mut.
use std::rc::Rc;
struct Foo<'a> { s: &'a String, n: Vec<u8> }
struct P { y: i32 }
fn get(_: &mut u8) {}
fn test(_: &mut i32) {}
fn param(key: u8) { get(&mut key); }
fn arm(o: Option<i32>) { match o { Some(x) => test(&mut x), None => {} } }
fn refmut() {
    let x = (1, 2);
    match x { (ref mut v, _) => { *v = 3; } }
}
fn rc(x: Rc<P>) { let _ = &mut x.y; }
fn rc2(mut x: Rc<i32>) { let _ = &mut *x; }
fn field(f: Foo) { f.s.push('x'); }
fn shared(v: &Vec<u8>) { v.push(1); }
fn fnmut() { let mut n = 0; let bar = || n += 1; bar(); }
// fine
fn ok(mut key: u8, f: &mut Foo, o: Option<i32>) {
    get(&mut key);
    f.n.push(1);
    match o { Some(mut x) => test(&mut x), None => {} }
    let mut y = (1, 2);
    match y { (ref mut v, _) => { *v = 3; } }
    let r = &mut y;
    r.0 = 1;
}
fn main() {}
