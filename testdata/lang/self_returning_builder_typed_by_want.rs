// `Ty::new().range(..)` returned as Ty<u32> (clap's value_parser!(u32)):
// the constructor's generic argument comes from the Self-returning
// method's wanted result.
use std::marker::PhantomData;
use std::ops::RangeInclusive;

#[derive(Debug, Clone)]
struct RangedI64ValueParser<T: TryFrom<i64> + Clone = i64> {
    bounds: (i64, i64),
    target: PhantomData<T>,
}

impl<T: TryFrom<i64> + Clone> RangedI64ValueParser<T> {
    fn new() -> Self {
        Self { bounds: (i64::MIN, i64::MAX), target: PhantomData }
    }
    fn range(mut self, r: RangeInclusive<i64>) -> Self {
        self.bounds = (*r.start(), *r.end());
        self
    }
    fn parse(&self, v: i64) -> Option<T> {
        if v < self.bounds.0 || v > self.bounds.1 {
            return None;
        }
        T::try_from(v).ok()
    }
}

trait Factory {
    type Parser;
    fn value_parser() -> Self::Parser;
}

impl Factory for u32 {
    type Parser = RangedI64ValueParser<u32>;
    fn value_parser() -> Self::Parser {
        let start: i64 = u32::MIN.into();
        let end: i64 = u32::MAX.into();
        RangedI64ValueParser::new().range(start..=end)
    }
}

fn main() {
    let p = <u32 as Factory>::value_parser();
    println!("{:?} {:?} {:?}", p.parse(7), p.parse(-1), p.bounds);
}
