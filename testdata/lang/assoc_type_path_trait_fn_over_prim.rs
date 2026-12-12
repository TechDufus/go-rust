// `I::Bound::min_value()` where `I::Bound = u8` (regex-syntax's IntervalSet
// negate): the call goes through the `Bound` trait the projection is bounded
// by, even though u8 has a same-named (deprecated) inherent fn.
trait Bound: Copy + Ord {
    fn min_value() -> Self;
    fn max_value() -> Self;
}

impl Bound for u8 {
    fn min_value() -> Self {
        b'a'
    }
    fn max_value() -> Self {
        b'z'
    }
}

impl Bound for char {
    fn min_value() -> Self {
        'A'
    }
    fn max_value() -> Self {
        'Z'
    }
}

trait Interval {
    type Bound: Bound;
    fn lower(&self) -> Self::Bound;
}

struct Bytes(u8);
impl Interval for Bytes {
    type Bound = u8;
    fn lower(&self) -> u8 {
        self.0
    }
}

struct Chars(char);
impl Interval for Chars {
    type Bound = char;
    fn lower(&self) -> char {
        self.0
    }
}

fn span<I: Interval>(i: &I) -> (I::Bound, I::Bound, bool) {
    let lo = I::Bound::min_value();
    let hi = I::Bound::max_value();
    (lo, hi, i.lower() > lo)
}

fn main() {
    println!("{:?}", span(&Bytes(b'q')));
    println!("{:?}", span(&Chars('A')));
    println!("{} {}", u8::min_value(), u8::max_value());
}
