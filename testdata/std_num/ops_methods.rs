// Integer methods: std::ops trait methods by name, checked / overflowing
// negation and abs, overflowing shifts; an unsuffixed literal receiver takes
// the one integer type whose impl has the method; an unsuffixed literal
// that only fits a wider type keeps its value (`0x100000001b3` as u64).
use std::ops::{Add, Mul, Neg, Not, Shl};

trait Cat {
    fn meow(&self) -> isize;
}

impl Cat for isize {
    fn meow(&self) -> isize {
        *self * 10
    }
}

fn main() {
    println!("{} {} {}", 15_i8.add(6i8), 7u64.mul(6), 3u8.shl(2u32));
    println!("{} {}", 5i32.neg(), true.not());
    println!("{:?} {:?} {:?}", 5i8.checked_neg(), i8::MIN.checked_neg(), 0u8.checked_neg());
    println!("{:?} {:?}", 3u8.checked_neg(), (-7i16).checked_abs());
    println!("{:?} {:?}", i32::MIN.checked_abs(), i32::MIN.overflowing_abs());
    println!("{:?} {:?}", 2u32.overflowing_neg(), i64::MIN.overflowing_neg());
    println!("{:?} {:?}", 1u32.overflowing_shl(4), 1u32.overflowing_shl(132));
    println!("{:?}", 0x10u32.overflowing_shr(36));
    println!("{}", 5.meow());
    let mut h: u64 = 0xcbf29ce484222325;
    for b in b"hello" {
        h ^= *b as u64;
        h = h.wrapping_mul(0x100000001b3);
    }
    println!("{:x}", h);
}
