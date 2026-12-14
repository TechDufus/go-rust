// `range.start_bound()` on an impl-level param `B: RangeBounds<i64>`
// (clap's `impl<T, B: RangeBounds<i64>> From<B> for RangedI64ValueParser<T>`):
// the impl's bound supplies T, also for RangeFull.
use std::marker::PhantomData;
use std::ops::{Bound, RangeBounds};

#[derive(Debug, Clone)]
struct P<T> {
    bounds: (Bound<i64>, Bound<i64>),
    target: PhantomData<T>,
}

impl<T: Clone, B: RangeBounds<i64>> From<B> for P<T> {
    fn from(range: B) -> Self {
        Self {
            bounds: (range.start_bound().cloned(), range.end_bound().cloned()),
            target: Default::default(),
        }
    }
}

fn main() {
    let a: P<u32> = (..).into();
    let b = P::<u8>::from(3..=9);
    let c: P<u16> = P::from(..4);
    println!("{:?} {:?} {:?}", a.bounds, b.bounds, c.bounds);
}
