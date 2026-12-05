//~ E0392
use std::marker::PhantomData;
struct A<T>;
struct B<'a, T> {
    x: &'a u8,
}
struct C<T> where T: Copy {
    x: u8,
}
enum E<T, U> {
    X(T),
    Y,
}
union Un<'a> {
    x: u8,
}
struct Ok1<T>(PhantomData<T>);
struct Ok2<'a, T: 'a>(&'a T);
struct Ok3<T, const N: usize>([T; N]);
struct Ok4<F>(fn() -> F);
struct Ok5<T>(Box<dyn Iterator<Item = T>>);
struct Ok6<T: Iterator>(T::Item);
struct Bad7<T, const N: usize>(T);
trait Tr {
    type Item;
}
// fine: B is constrained by the bound on A, and Self uses every parameter
struct Ok7<A: Tr<Item = B>, B>(A);
struct Ok8<I, T>(std::marker::PhantomData<fn() -> <Self as Tr>::Item>)
where
    Self: Tr;
impl<I> Tr for Ok8<I, u8> {
    type Item = I;
}
fn main() {}
