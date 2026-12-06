// Literal errors rustc reports while keeping the token: each digit invalid
// for the base of a binary or octal literal, and an integer literal that
// does not fit in 128 bits (any base).
#![allow(unused)]
fn main() {
    0o18;
    0o1234_9_5670;
    0b121;
    0b10_10301;
    let a = 340282366920938463463374607431768211456;
    let b = 0xffff_ffff_ffff_ffff_ffff_ffff_ffff_ffff_ff;
    // fine
    let c = 340282366920938463463374607431768211455u128;
    let d = 0o17_7;
    let e = 0b1_0;
    let f = 0xff_ff;
}
