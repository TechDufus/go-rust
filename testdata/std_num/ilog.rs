// ilog10 / ilog2 and their checked_ variants on signed and unsigned ints:
// None for non-positive arguments, and ilog of 0 panics as in rustc.
fn main() {
    println!("{:?} {:?} {:?}", 1000u32.checked_ilog10(), 0u32.checked_ilog10(), 99u32.checked_ilog10());
    println!("{:?} {:?} {:?}", 1u8.checked_ilog2(), 0u8.checked_ilog2(), 255u8.checked_ilog2());
    println!("{:?} {:?}", (-5i64).checked_ilog10(), 12345i64.checked_ilog10());
    println!("{} {}", 4096u64.ilog2(), 10u16.ilog10());
    let z: u32 = std::hint::black_box(0);
    println!("{}", z.ilog10());
}
