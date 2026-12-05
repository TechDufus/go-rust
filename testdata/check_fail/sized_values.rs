//~ E0277
use std::fmt::Display;
fn needs_sized<T>() {}
fn maybe<T: ?Sized>() {}
fn by_val<T: ?Sized>(a: T) {}
fn calls<U: ?Sized>() {
    std::mem::size_of::<U>();
    needs_sized::<U>();
    maybe::<U>();
}
fn ok<T: ?Sized>(_a: &T) {}
fn derefs(x: &dyn Display, s: &str, v: &[u8]) {
    let _x = *x;
    let y = *s;
    let z = *v;
    let w = &*s;
    let n = *"";
}
// fine: an impl header over [T] with T: ?Sized, and a local bound to a
// call returning impl Trait
struct Node<T: ?Sized>(Box<T>);
impl<T: Clone + ?Sized> Clone for Node<[T]> {
    fn clone(&self) -> Self {
        Node(Box::clone(&self.0))
    }
}
fn make() -> impl Display {
    1
}
fn main() {
    let _m = make();
}
