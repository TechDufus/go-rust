trait Float: Copy {
    const MANTISSA_DIGITS: u32;
    const MAX: Self;
    const BITS: u32;
}
impl Float for f32 {
    const MANTISSA_DIGITS: u32 = Self::MANTISSA_DIGITS;
    const MAX: Self = Self::MAX;
    const BITS: u32 = 32;
}
impl Float for f64 {
    const MANTISSA_DIGITS: u32 = Self::MANTISSA_DIGITS;
    const MAX: Self = Self::MAX;
    const BITS: u32 = 64;
}
trait Width {
    const BITS: u32;
}
impl Width for u8 {
    const BITS: u32 = 99; // u8::BITS (inherent) is 8
}
fn digits<F: Float>() -> u32 {
    F::MANTISSA_DIGITS + F::BITS
}
fn main() {
    println!("{} {}", digits::<f32>(), digits::<f64>());
    println!("{} {}", <f32 as Float>::MAX, <f64 as Float>::MANTISSA_DIGITS);
    println!("{} {}", u8::BITS, <u8 as Width>::BITS);
}
