//~ E0277
trait Get {
    type Value;
}
trait Hold {
    type U: Clone;
    type V: Copy + Get;
}
struct A;
struct NoClone;
impl Get for A {
    type Value = u8;
}
impl Hold for A {
    type U = str;
    type V = A;
}
struct B;
impl Hold for B {
    type U = String;
    type V = NoClone;
}
struct C<T>(T);
impl<T> Hold for C<T> {
    type U = T;
    type V = u8;
}
fn uhoh<T>(_foo: <T as Get>::Value) {}
fn fine<T: Get>(_foo: <T as Get>::Value) {}
trait Other {
    fn m(&self, _bar: <Self as Get>::Value) where Self: Sized {}
}
trait Sub: Get {
    fn m(&self, _bar: <Self as Get>::Value) {}
}
fn rep<T>(x: T) -> [T; 3] {
    [x; 3]
}
fn rep_ok<T: Copy>(x: T) -> [T; 3] {
    [x; 3]
}
fn rep_one<T>(x: T) -> [T; 1] {
    [x; 1]
}
fn main() {
    let _ = [String::new(); 2];
    let _ = [Vec::<u8>::new(); 0];
    let _ = [NoClone; 4];
    let _ = [None::<String>; 2];
    let _ = [1u8; 4];
    // fine: vec! clones, `_` is inferred as 1, alias bodies are not checked
    let _ = vec![String::new(); 3];
    let _: [String; 1] = [String::new(); _];
    let _: Proj<u8> = 1;
}
type Proj<T> = <T as Get>::Value;
impl Get for u8 {
    type Value = u8;
}
fn tied<I: Get<Value = J>, J>(_i: I)
where
    <I as Get>::Value: Clone,
{
    let _ = [only_clone::<J>(); 0];
}
fn only_clone<T: Clone>() -> T {
    panic!()
}
