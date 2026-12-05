//~ E0310
use std::any::{Any, TypeId};
use std::fmt::Debug;
trait Tr {}
trait St: 'static {}
struct S<T>(&'static T);
struct N<T> {
    f: fn() -> &'static T,
}
struct Ok1<T: 'static>(&'static T);
struct Ok2<T>(&'static T)
where
    T: 'static;
fn assert_static<T: 'static>() {}
fn f<T>() {
    let _: &'static T;
    assert_static::<T>();
    let _ = TypeId::of::<T>();
}
fn g<T: 'static>() {
    let _: &'static T;
    assert_static::<T>();
}
fn h<T: Any>() {
    assert_static::<T>();
}
fn i<T: St>() {
    assert_static::<T>();
}
fn boxed<T: Debug>(v: T) -> Box<dyn Debug> {
    Box::new(v)
}
fn boxed_ok<T: Debug + 'static>(v: T) -> Box<dyn Debug> {
    Box::new(v)
}
fn boxed_a<'a, T: Debug + 'a>(v: T) -> Box<dyn Debug + 'a> {
    Box::new(v)
}
// fine: the return type's definition implies T: 'static in the body
struct Token<T: 'static>(T);
fn implied<T>(t: T) -> Token<T> {
    let _: &'static T;
    Token(t)
}
fn main() {}
