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
    fn plain(self: &Self) {}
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
    let b: Box<A> = Box::new(A);
    b.foo();
    let rc: Rc<C> = Rc::new(C);
    rc.rc();
    C.plain();
    (&C).plain();
}
