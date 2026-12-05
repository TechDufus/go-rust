// `impl Trait` argument positions carry their bounds like type parameters,
// and impls written for `&A`/`&mut A` do not cover `A` itself.
use std::ops::Deref;
trait Trait {}
struct A;
struct B;
impl Trait for &A {}
impl Trait for &mut A {}
impl Trait for &B {}
impl Trait for Vec<i32> {}
impl Trait for u32 {}
fn foo<X: Trait>(_: X) {}
fn arg(_: impl Trait) {}
struct MyRef(u32);
impl Deref for MyRef {
    type Target = u32;
    fn deref(&self) -> &u32 {
        &self.0
    }
}
fn main() {
    foo(A);
    foo(B);
    arg(&mut vec![1]);
    arg(MyRef(0));
    // fine: the impls' shapes, a user type named Box
    foo(&A);
    foo(&mut A);
    arg(&B);
    arg(vec![1]);
    arg(1u32);
    arg(1);
    needs_get(Box(1));
}
struct Box<T>(T);
trait Get {}
impl<T> Get for Box<T> {}
fn needs_get(_: impl Get) {}
