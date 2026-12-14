// Autoref specialization (clap's value_parser!): `(&&auto).value_parser()`
// takes the impl at the shallowest probe step whose bounds hold: a
// Factory type's own parser, else FromStr's, else the fallback.
use std::marker::PhantomData;
use std::ops::RangeInclusive;

#[derive(Clone)]
pub struct Ranged<T> {
    lo: i64,
    hi: i64,
    t: PhantomData<T>,
}

impl<T> std::fmt::Debug for Ranged<T> {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Ranged({}..={})", self.lo, self.hi)
    }
}

impl<T> Ranged<T> {
    fn new() -> Self {
        Ranged { lo: i64::MIN, hi: i64::MAX, t: PhantomData }
    }
    fn range(mut self, r: RangeInclusive<i64>) -> Self {
        self.lo = *r.start();
        self.hi = *r.end();
        self
    }
}

#[derive(Debug, Clone)]
pub struct Anon(&'static str);

pub trait Factory {
    type Parser;
    fn value_parser() -> Self::Parser;
}

impl Factory for u8 {
    type Parser = Ranged<u8>;
    fn value_parser() -> Self::Parser {
        Ranged::new().range(0..=255)
    }
}

#[derive(Debug)]
pub struct Plain;

pub struct Infer<T>(PhantomData<T>);

impl<T> Infer<T> {
    pub fn new() -> Self {
        Infer(PhantomData)
    }
}

pub mod prelude {
    use super::*;
    pub trait ImplsFactory {
        type Parser;
        fn value_parser(&self) -> Self::Parser;
    }
    impl<P: Factory> ImplsFactory for &&Infer<P> {
        type Parser = P::Parser;
        fn value_parser(&self) -> Self::Parser {
            P::value_parser()
        }
    }
    pub trait ImplsFromStr {
        fn value_parser(&self) -> Anon;
    }
    impl<F: std::str::FromStr> ImplsFromStr for &Infer<F> {
        fn value_parser(&self) -> Anon {
            Anon("fromstr")
        }
    }
    pub trait ImplsOther {
        fn value_parser(&self) -> Anon;
    }
    impl<O> ImplsOther for Infer<O> {
        fn value_parser(&self) -> Anon {
            Anon("other")
        }
    }
}

macro_rules! value_parser {
    ($name:ty) => {{
        use crate::prelude::*;
        let auto = Infer::<$name>::new();
        (&&&auto).value_parser()
    }};
}

fn main() {
    let p = value_parser!(u8).range(1..=16);
    println!("{:?}", p);
    println!("{:?}", value_parser!(u8));
    println!("{:?} {:?}", value_parser!(i32), value_parser!(Plain));
}
