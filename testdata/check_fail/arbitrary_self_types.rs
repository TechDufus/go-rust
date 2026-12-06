// E0658: a user type wrapping Self (`Ptr<Self>`, also behind `&` or std
// pointers) as the type of `self` needs `arbitrary_self_types`; std pointers
// to Self and the self type itself do not.
#![allow(unused)]
use std::{ops::Deref, rc::Rc, pin::Pin, sync::Arc};
struct Ptr<T: ?Sized>(Box<T>);
impl<T: ?Sized> Deref for Ptr<T> { type Target = T; fn deref(&self) -> &T { &*self.0 } }
trait Foo { fn foo(self: Ptr<Self>); }
struct Bar;
impl Foo for Bar { fn foo(self: Ptr<Self>) {} }
impl Bar {
    fn bar(self: Box<Ptr<Self>>) {}
    fn c(self: &Ptr<Bar>) {}
}
// fine
struct Wrap<T>(T);
impl Wrap<u8> {
    fn a(self: Box<Self>) {}
    fn b(self: Rc<Self>) {}
    fn d(self: Arc<Self>) {}
    fn e(self: Pin<&mut Self>) {}
    fn f(self: Box<Rc<Self>>) {}
    fn g(self: &Wrap<u8>) {}
    fn h(self: Wrap<u8>) {}
}
fn main() {}
