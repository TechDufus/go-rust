// A reference or Box implements a user trait only through an impl written
// for that shape: `&S` needs `impl Tr for &S` (not `for S` or `for &mut
// S`), `Box<dyn Tr>` needs `impl Tr for Box<..>`.
trait Tr {}
struct S;
struct M;
impl Tr for S {}
impl Tr for &mut M {}
fn takes<T: Tr>(_: T) {}
fn take_box(b: Box<dyn Tr>) {
    takes(b);
}
fn main() {
    let mut s = S;
    takes(&s);
    let mut m = M;
    takes(&m);
    takes(&mut s);
    // fine: the shapes the impls name, a literal that may become i32, an
    // explicit type argument the argument coerces to
    takes(S);
    takes(&mut m);
    mine(&1);
    length::<i32, &[i32]>(&[1, 2]);
    take_box(Box::new(S));
}
trait Mine {}
impl Mine for &i32 {}
impl<T: Mine> Tr for Option<T> {}
trait Iter<A> {}
impl<'a, A> Iter<A> for &'a [A] {}
fn length<A, T: Iter<A>>(_: T) {}
fn mine<T: Mine>(_: T) {}
fn lit() {
    takes(Some(&1));
}
// a bound does not unsize `&[T; N]` to `&[T]`, unless a type argument or
// a slice expression makes it one
fn arrays() {
    let z = [0, 1, 2, 3];
    length(&z);
    length::<i32, &[i32]>(&z);
    length(&z[..]);
}
