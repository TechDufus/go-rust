// Locals drop in reverse declaration order: a holder declared before x
// whose destructor sees what it holds (a user Drop impl, also inside Rc,
// Arc, Box, Option, ...) must not hold a borrow of x (E0597). Associated
// functions of user types (`Bag::new()`) are typed by the inference pass.
use std::rc::Rc;
use std::sync::Arc;
struct Foo<'a>(&'a String);
impl<'a> Drop for Foo<'a> {
    fn drop(&mut self) {}
}
struct Plain<'a>(&'a String);
struct Bag<T>(Vec<T>);
impl<T> Drop for Bag<T> {
    fn drop(&mut self) {}
}
impl<T> Bag<T> {
    fn new() -> Self {
        Bag(Vec::new())
    }
    fn push(&mut self, t: T) {
        self.0.push(t);
    }
}
fn same_scope() {
    let (h, x);
    x = String::new();
    h = Foo(&x);
}
fn outer_holder() {
    let h;
    {
        let x = String::new();
        h = Foo(&x);
    }
}
fn wrappers() {
    let (a, b, x);
    x = String::new();
    a = Arc::new(Foo(&x));
    b = Rc::new(Some(Foo(&x)));
}
fn bag() {
    let mut v = Bag::new();
    let x: i8 = 3;
    v.push(&x);
}
fn typed() {
    let v = Bag::new();
    let _: () = v;
    let _: Bag<u8> = v;
    let _ = Bag::<i8>::new().push(1u8);
}
// fine: the borrowed local declared first, holders without Drop, a
// reassignment before the local dies, a moved holder
fn ok() {
    let x = String::new();
    let _h = Foo(&x);
    let (p, y);
    y = String::new();
    p = Plain(&y);
    let _ = p;
    let mut q = Foo(&x);
    {
        let z = String::new();
        q = Foo(&z);
        q = Foo(&x);
    }
    let _ = q;
    let w = String::new();
    let mut v = Bag::new();
    v.push(&w);
}
fn main() {
    same_scope();
    outer_holder();
    wrappers();
    bag();
    typed();
    ok();
}
