//~ noncode:7
// Integer literals out of range for their inferred type (overflowing_literals
// is an error by default; `allow(warnings)` does not cover it).
#![allow(warnings)]
fn takes(_: u16) {}
struct S { f: i16 }
fn main() {
    let _: u8 = 256;
    let _: i8 = 200;
    let _: i8 = -129;
    takes(70000);
    let _ = S { f: 40000 };
    let x = 300;
    let _: u8 = x;
    let _ = 1e40_f32;
    // fine: in range, negated minimum, hex patterns, other types
    let _: i8 = -128;
    let _: u8 = 255;
    let _: u32 = 0xFFFF_FFFF;
    let _: u64 = 18446744073709551615;
    let _ = 3_000_000_000u64;
    let _: f64 = 1e40;
}
