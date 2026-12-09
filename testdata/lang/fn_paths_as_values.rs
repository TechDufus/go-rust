// Function paths as values and calls on projections: `Clone::clone` /
// `String::len` / `ToString::to_string` passed where a closure is wanted
// (generic_array's `self.map(Clone::clone)`), and
// `<Self as Tr>::Assoc::f()` (digest's `OutputSize::to_usize()`).
use std::marker::PhantomData;

pub trait Unsigned {
    fn to_usize() -> usize;
}
pub struct U8;
impl Unsigned for U8 {
    fn to_usize() -> usize {
        8
    }
}
pub struct U16;
impl Unsigned for U16 {
    fn to_usize() -> usize {
        16
    }
}

pub trait OutputSizeUser {
    type OutputSize: Unsigned;
}

pub struct Core<O> {
    _o: PhantomData<O>,
}
impl<O: Unsigned> OutputSizeUser for Core<O> {
    type OutputSize = O;
}

pub struct Wrapper<T> {
    inner: T,
}
impl<T: OutputSizeUser> OutputSizeUser for Wrapper<T> {
    type OutputSize = T::OutputSize;
}

pub trait Digest: OutputSizeUser {
    fn output_size() -> usize {
        Self::OutputSize::to_usize()
    }
    fn qualified() -> usize {
        <Self as OutputSizeUser>::OutputSize::to_usize()
    }
}
impl<T: OutputSizeUser> Digest for Wrapper<T> {}

fn main1() {
    let w = Wrapper { inner: Core::<U16> { _o: PhantomData } };
    let _ = &w.inner;
    println!("{} {}", Wrapper::<Core<U16>>::output_size(), Wrapper::<Core<U8>>::qualified());
}

trait Seq {
    type Item;
    fn map_all<U, F: FnMut(Self::Item) -> U>(self, f: F) -> Vec<U>;
}

impl<'a, T> Seq for &'a [T] {
    type Item = &'a T;
    fn map_all<U, F: FnMut(&'a T) -> U>(self, f: F) -> Vec<U> {
        self.iter().map(f).collect()
    }
}

fn apply<T, U, F: Fn(T) -> U>(x: T, f: F) -> U {
    f(x)
}

fn main2() {
    let v = [String::from("a"), String::from("bc")];
    let s: &[String] = &v;
    let owned: Vec<String> = s.map_all(Clone::clone);
    println!("{:?}", owned);
    let lens: Vec<usize> = s.map_all(String::len);
    println!("{:?}", lens);
    println!("{} {}", apply(&7u32, ToString::to_string), apply(3i64, i64::abs));
}

fn main() {
    main1();
    main2();
}
