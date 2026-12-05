//~ E0252 E0428
mod bar {
    pub fn baz() {}
    pub struct A;
}
mod foo {
    pub fn baz() {}
    pub struct B;
}
use bar::baz;
use foo::baz;
use bar::{A, A};
use foo::{B as A2, B as A2};
struct Bar;
struct Bar;
fn f() {}
pub fn f() {}
enum E { X, Y, X }
trait T {
    fn m(&self);
    fn m(&self);
}
// fine: a type and a value of the same name, a fn and a module
struct S {}
fn S() {}
mod g {}
fn g() {}
fn main() {
    fn inner() {}
    {
        fn inner() {}
    }
}
