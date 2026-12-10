// An impl whose self type is built by a type macro (`impl<A> TupleCollect for
// ($(ignore_ident!($Y, A),)*)`, itertools) satisfies bounds natively.
pub trait TupleCollect: Sized {
    type Item;
    fn num_items() -> usize;
    fn first(&self) -> &Self::Item;
}

pub trait HomogeneousTuple: TupleCollect {}

impl<T: TupleCollect> HomogeneousTuple for T {}

macro_rules! ignore_ident {
    ($id:ident, $($t:tt)*) => {
        $($t)*
    };
}

macro_rules! count_ident {
    () => {0};
    ($i0:ident $($i:ident)*) => {1 + count_ident!($($i)*)};
}

macro_rules! impl_tuple_collect {
    ($dummy:ident,) => {};
    ($dummy:ident, $($Y:ident,)*) => (
        impl_tuple_collect!($($Y,)*);
        impl<A> TupleCollect for ($(ignore_ident!($Y, A),)*) {
            type Item = A;
            fn num_items() -> usize {
                count_ident!($($Y)*)
            }
            fn first(&self) -> &A {
                &self.0
            }
        }
    )
}

impl_tuple_collect!(dummy, a, b, c,);

pub struct Wins<I, T>
where
    I: Iterator<Item = T::Item>,
    T: HomogeneousTuple,
{
    iter: I,
    last: Option<T>,
}

impl<I, T> Iterator for Wins<I, T>
where
    I: Iterator<Item = T::Item>,
    T: HomogeneousTuple + Clone,
    T::Item: Clone,
{
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        self.iter.next().map(|_| T::num_items())
    }
}

fn wins<I, T>(iter: I) -> Wins<I, T>
where
    I: Iterator<Item = T::Item>,
    T: HomogeneousTuple,
{
    Wins { iter, last: None }
}

fn main() {
    let v = vec![1, 2, 3];
    let w: Wins<std::slice::Iter<i32>, (&i32, &i32)> = wins(v.iter());
    println!("{:?}", w.map(|n| n * 10).collect::<Vec<_>>());
    println!("{}", <(u8, u8, u8)>::num_items());
    println!("{}", (7u8, 8u8).first());
}
