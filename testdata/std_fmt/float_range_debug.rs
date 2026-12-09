// Float Display / Debug: shortest round-trip digits, positional Display,
// Debug ".0" and e-notation outside 1e-4..1e16, f32 digits, width and
// precision with NaN / inf; std ranges Debug as a..b / a..=b / a.. / ..b.
fn floats() {
    println!("{} {} {}", 0.1 + 0.2, 1.0 / 3.0, 2.0f64);
    println!("{} {} {}", 1e21, 1e-7, -0.0f64);
    println!("{} {} {}", 0.1f32, 1.0f32 / 3.0, 16777216.0f32);
    println!("{:?} {:?} {:?}", 0.1f32, 1e16, 9999999999999998.0);
    println!("{:?} {:?} {:?}", 0.0001, 0.00001, f32::MAX);
    println!("{} {:?}", f64::MIN_POSITIVE, f64::MIN_POSITIVE);
    println!("[{:.3}] [{:>8.2}] [{:<6}] [{:^7?}]", 2.0f64 / 3.0, -1.005, 1.5f32, 0.25);
    println!("[{:>6}] [{:6?}] [{:.1}]", f64::NAN, f64::NEG_INFINITY, f64::INFINITY);
    println!("{}", 123456789012345680000.0f64);
}
#[derive(Debug)]
struct P(f64, f32);
fn float_aggregates() {
    println!("{:?} {:?} {:?}", 2.0f64, Some(3.0f32), (1.0f64, 2.5f64));
    println!("{:?} {:?}", vec![1.0f64, 2.0], P(4.0, 0.5));
    println!("{:?}", [f64::INFINITY, -0.0, 1e21, 1e-7]);
}
fn range_dbg() {
    let v: Vec<std::ops::RangeInclusive<u32>> = vec![65..=80, 97..=122];
    println!("{:?}", v);
    println!("{:?} {:?} {:?}", 1..4, 'a'..='c', 2u8..);
    println!("{:?} {:?}", ..5, ..=6i64);
    println!("{:#?}", vec![1..2]);
    println!("{:?}", Some(-1.5f64..2.0));
}
fn main() {
    floats();
    float_aggregates();
    range_dbg();
}
