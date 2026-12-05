//~ E0507
use std::rc::Rc;
struct Foo;
impl Foo {
    fn consume(self) {}
    fn look(&self) {}
}
fn by_ref(foo: &Foo, m: &mut Foo) {
    foo.consume();
    m.consume();
    foo.look();
}
struct Bar;
trait Take {
    fn take_it(self);
}
impl Take for &Bar {
    fn take_it(self) {}
}
fn fine(v: &Vec<String>, o: &Option<u8>, b: &Bar) {
    // fine: &Vec iterates by reference, Option<u8> is Copy, Take is for &Bar
    for _s in v.into_iter() {}
    let _ = o.map(|x| x + 1);
    b.take_it();
}
fn main() {
    let s = String::new();
    let _x = *&s;
    let _y = *Rc::new(String::new());
    let r = &s;
    let _z = { *r };
    let n = 3;
    let _ok = *&n;
    let _ok2 = { *&n };
}
