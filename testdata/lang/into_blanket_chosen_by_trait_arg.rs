// Several `impl<I: Into<X>> IntoResettable<X> for I` blankets: an untyped
// range literal passed where IntoResettable<ValueRange> is wanted selects
// the ValueRange blanket (clap's num_args(0..)).
use std::ops::{RangeFrom, RangeInclusive};

#[derive(Debug, Clone, Copy)]
struct ValueRange {
    start: usize,
    end: usize,
}

impl From<usize> for ValueRange {
    fn from(n: usize) -> Self {
        ValueRange { start: n, end: n }
    }
}

impl From<RangeFrom<usize>> for ValueRange {
    fn from(r: RangeFrom<usize>) -> Self {
        ValueRange { start: r.start, end: usize::MAX }
    }
}

impl From<RangeInclusive<usize>> for ValueRange {
    fn from(r: RangeInclusive<usize>) -> Self {
        ValueRange { start: *r.start(), end: *r.end() }
    }
}

#[derive(Debug)]
enum Resettable<T> {
    Value(T),
    Reset,
}

trait IntoResettable<T> {
    fn into_resettable(self) -> Resettable<T>;
}

#[derive(Debug, Clone)]
struct Str(String);
impl From<&str> for Str {
    fn from(s: &str) -> Self {
        Str(s.to_string())
    }
}
impl<I: Into<Str>> IntoResettable<Str> for I {
    fn into_resettable(self) -> Resettable<Str> {
        Resettable::Value(self.into())
    }
}

impl<I: Into<ValueRange>> IntoResettable<ValueRange> for I {
    fn into_resettable(self) -> Resettable<ValueRange> {
        Resettable::Value(self.into())
    }
}

#[derive(Debug, Default)]
struct Arg {
    num_args: Option<ValueRange>,
}

impl Arg {
    fn num_args(mut self, qty: impl IntoResettable<ValueRange>) -> Self {
        self.num_args = match qty.into_resettable() {
            Resettable::Value(v) => Some(v),
            Resettable::Reset => None,
        };
        self
    }
}

fn main() {
    println!("{:?}", Arg::default().num_args(1..));
    println!("{:?}", Arg::default().num_args(2..=5));
    println!("{:?}", Arg::default().num_args(3));
    let r: Resettable<u8> = Resettable::Reset;
    println!("{:?}", r);
}
