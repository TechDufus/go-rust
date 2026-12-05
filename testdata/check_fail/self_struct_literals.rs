//~ E0308
struct Foo<A> {
    inner: A,
}
trait Bar {
    fn bar();
}
impl Bar for Foo<i32> {
    fn bar() {
        Self { inner: 1.5f32 };
    }
}
impl Foo<u8> {
    fn ok() -> Self {
        // fine: the field type comes from the impl's self type
        Self { inner: 7 }
    }
}
fn main() {
    let _ = Foo::<i32> { inner: 1.5f32 };
}
