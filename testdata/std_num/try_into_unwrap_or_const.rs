// `x.try_into().unwrap_or(MAX)` with no annotation (tokio's TimeSource):
// the target integer type comes from the default, a const item or a
// suffixed literal.
use std::convert::TryInto;
use std::time::Duration;

const MAX: u64 = u64::MAX - 2;

fn tick(d: Duration) -> u64 {
    let ms = d.as_millis().try_into().unwrap_or(MAX);
    ms.min(MAX)
}

fn small(x: i64) -> u8 {
    let v = x.try_into().unwrap_or(255u8);
    v
}

fn main() {
    println!("{}", tick(Duration::from_millis(1234)));
    println!("{}", tick(Duration::from_secs(u64::MAX)));
    println!("{} {} {}", small(7), small(300), small(-1));
    let big: u128 = 1 << 70;
    let r: Result<u64, _> = big.try_into();
    println!("{:?}", r.is_err());
}
