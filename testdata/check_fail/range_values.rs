// E0308: range expressions have the std range types (`a..b` is
// `Range<T>`, `..b` `RangeTo<T>`, ...), so one used where a number, a
// reference or another range is expected is a mismatch.
#![allow(unused)]
fn take_range(_r: &[u8]) {}
fn idx(_n: usize) {}
fn a() { let _ = [0; ..10]; }
fn b() { take_range(0..1); }
fn c() { idx(1..2); }
fn d() { let r: std::ops::Range<u8> = 1..=3; }
// fine
fn e(v: &[u8]) {
    let r: std::ops::Range<usize> = 0..2;
    let s = &v[1..];
    for i in (0..3).rev() {}
    let n: usize = (0..4).len();
}
fn main() {}
