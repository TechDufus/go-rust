// Explicit generic arguments must match the parameters they bind: on
// functions, associated functions, methods (also trait methods on a typed
// receiver), and on the type segment of a value path (E0107).
struct S;
impl S {
    fn f() {}
    fn early<'a, 'b>(&self) {}
    fn g<T>(&self, _: T) {}
}
trait Tr {
    fn m(&self, _: ()) {}
}
impl Tr for () {}
trait Bar {
    fn bar<T>(&self, _: T) {}
}
impl Bar for i32 {}
struct Foo<A, B = u8>(A, B);
impl<A, B> Foo<A, B> {
    fn new() {}
}
struct L<'a, 'b>(&'a u8, &'b u8);
fn foo<T: ?Sized>(_: impl AsRef<T>) {}
fn two<T: ?Sized, U: ?Sized>(_: &T, _: &U) {}
fn main() {
    S::f::<i64>();
    ().m::<()>(());
    2i32.bar::<i32, u8>(0);
    Foo::<isize, u8, bool>::new();
    L::<'static>(&0, &0);
    foo::<str, String>("".to_string());
    two::<[u8]>("a", b"a");
    // fine
    S.early::<'static, 'static>();
    S.g::<u8>(1);
    S.g::<_>(1);
    2i32.bar::<i32>(0);
    Foo::<isize>::new();
    Foo::<isize, u16>::new();
    Foo::<isize, u16>(1, 2);
    foo::<str>("".to_string());
    two::<str, [u8]>("a", b"a");
    let _ = L(&0, &0);
    let _ = L::<'static, 'static>(&0, &0);
    let _ = Vec::<u8>::new();
    let _ = Option::<u8>::None;
    let _: Vec<u8> = vec![1].into_iter().collect::<Vec<_>>();
    let _ = "1".parse::<u8>();
}
