// A type whose layout needs itself (`[u8; size_of::<Foo>()]` in a field)
// is E0391 at the length expression; gorust used to overflow its stack.
use std::mem::size_of;
struct W<T>(T);
struct Foo {
    bytes: [u8; size_of::<Foo>()],
}
// fine: nested instantiations of one generic type are not a cycle
struct Nested {
    a: [u8; size_of::<W<W<u8>>>()],
    b: W<W<W<u16>>>,
}
fn main() {
    let _ = size_of::<Nested>() + size_of::<W<W<W<u32>>>>();
}
