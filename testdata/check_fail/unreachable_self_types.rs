//~ E0599
use std::rc::Rc;
trait B { fn foo(self: Box<Self>); }
struct A;
impl B for A {
    fn foo(self: Box<Self>) {}
}
struct C;
impl C {
    fn rc(self: Rc<Self>) {}
    fn len(self: &&C) {}
}
fn main() {
    A.foo();
    C.rc();
    C.len();
    // fine: the receiver has the wrapper
    Box::new(A).foo();
    Rc::new(C).rc();
    (&&C).len();
    let r = &C;
    (&r).len();
}
