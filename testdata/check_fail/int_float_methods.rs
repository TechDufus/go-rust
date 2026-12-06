// E0308: results of the inherent methods of integers and floats have their
// std types (`checked_*` an `Option` of the receiver's type, `pow` the
// receiver's type, `sqrt` the float's).
#![allow(unused)]
fn a() { let x: i32 = 3i32.checked_abs(); }
fn b() { let x: i32 = 3i32.checked_add(1); }
fn c() { let y: u8 = 3i32.pow(2); }
fn d(f: f64) { let r: f32 = f.sqrt(); }
fn e(n: u64) { let b: u32 = n.is_power_of_two(); }
fn g(x: &i16) { let (v, o): (i16, u8) = x.overflowing_add(1); }
// fine
fn h(n: u64, f: f32, x: &i16) {
    let a: u64 = n.pow(3).wrapping_mul(2);
    let b: Option<u64> = n.checked_sub(1);
    let c: f32 = f.powi(2).max(1.0);
    let (v, o): (i16, bool) = x.overflowing_add(1);
    let z: u32 = n.count_ones();
}
fn main() {}
