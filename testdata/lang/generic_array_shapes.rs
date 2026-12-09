// Shapes generic_array relies on: an impl naming the type's parameters
// differently (`struct GenericArray<T, U>` / `impl<T, N> GenericArray<T, N>`)
// with N inferred from the wanted type, `U::ArrayType` through a bound whose
// trait takes T (`U: ArrayLength<T>`), an untyped `Builder::new()` pinned by a
// later `b.into_inner()` returned as Self, `zip(&mut it)` advancing it, and
// a free fn's T inferred through `I: IntoIterator<Item = T>`.
use std::marker::PhantomData;

pub struct UTerm;
pub struct B1;
pub struct UInt<U, B> {
    _m: PhantomData<(U, B)>,
}
pub trait Unsigned {
    const USIZE: usize;
}
impl Unsigned for UTerm {
    const USIZE: usize = 0;
}
impl<U: Unsigned> Unsigned for UInt<U, B1> {
    const USIZE: usize = U::USIZE * 2 + 1;
}
pub type U1 = UInt<UTerm, B1>;
pub type U3 = UInt<U1, B1>;

pub trait ArrayLength<T>: Unsigned {
    type ArrayType;
}
impl<T> ArrayLength<T> for UTerm {
    type ArrayType = Vec<T>;
}
impl<T, N: ArrayLength<T>> ArrayLength<T> for UInt<N, B1> {
    type ArrayType = Vec<T>;
}

pub struct GenericArray<T, U: ArrayLength<T>> {
    data: U::ArrayType,
}

pub struct Builder<T, N: ArrayLength<T>> {
    items: Vec<T>,
    position: usize,
    _n: PhantomData<N>,
}

impl<T, N: ArrayLength<T, ArrayType = Vec<T>>> Builder<T, N> {
    fn new() -> Self {
        Builder { items: Vec::new(), position: 0, _n: PhantomData }
    }
    fn push(&mut self, t: T) {
        self.items.push(t);
        self.position += 1;
    }
    fn into_inner(self) -> GenericArray<T, N> {
        GenericArray { data: self.items }
    }
}

impl<T, N> GenericArray<T, N>
where
    N: ArrayLength<T, ArrayType = Vec<T>>,
{
    pub fn from_exact_iter<I: IntoIterator<Item = T>>(iter: I) -> Option<Self> {
        let mut iter = iter.into_iter();
        let mut b = Builder::new();
        let slots: Vec<usize> = (0..N::USIZE).collect();
        slots.iter().zip(&mut iter).for_each(|(_, src)| {
            b.push(src);
        });
        if b.position != N::USIZE || iter.next().is_some() {
            return None;
        }
        Some(b.into_inner())
    }
    pub fn len(&self) -> usize {
        self.data.len()
    }
}

impl<T: Clone, N> GenericArray<T, N>
where
    N: ArrayLength<T, ArrayType = Vec<T>>,
{
    pub fn clone_from_slice(list: &[T]) -> GenericArray<T, N> {
        Self::from_exact_iter(list.iter().cloned()).expect("length")
    }
}

fn first<T, I: IntoIterator<Item = T>>(iter: I) -> Option<T> {
    iter.into_iter().next()
}

fn main() {
    let a: GenericArray<u32, U3> = GenericArray::clone_from_slice(&[1, 2, 3]);
    println!("{} {:?}", a.len(), a.data);
    let s: GenericArray<String, U1> = GenericArray::clone_from_slice(&[String::from("x")]);
    println!("{:?}", s.data);
    println!("{}", GenericArray::<u8, U3>::from_exact_iter(vec![1u8, 2]).is_none());
    println!("{}", GenericArray::<u8, U1>::from_exact_iter(vec![1u8, 2]).is_none());
    println!("{:?} {:?}", first(vec![7u32, 8]), first(vec![String::from("a")]));
}
