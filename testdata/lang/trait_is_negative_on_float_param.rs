// `F::is_negative(bits)` with F = f64 is the trait's default method: floats
// have no inherent is_negative (zmij formats -0.0 as "-0.0").
use std::ops::Shr;

trait UInt: Copy + From<u8> + PartialEq + Shr<i32, Output = Self> + Shr<u8, Output = Self> {}
impl UInt for u32 {}
impl UInt for u64 {}

trait FloatTraits: Copy {
    const NUM_BITS: i32;
    type SigType: UInt;
    fn to_bits(self) -> Self::SigType;
    fn is_negative(bits: Self::SigType) -> bool {
        (bits >> (Self::NUM_BITS - 1)) != Self::SigType::from(0)
    }
}

impl FloatTraits for f64 {
    const NUM_BITS: i32 = 64;
    type SigType = u64;
    fn to_bits(self) -> u64 {
        self.to_bits()
    }
}

impl FloatTraits for f32 {
    const NUM_BITS: i32 = 32;
    type SigType = u32;
    fn to_bits(self) -> u32 {
        self.to_bits()
    }
}

unsafe fn write<F: FloatTraits>(value: F, mut buffer: *mut u8) -> *mut u8 {
    let bits = value.to_bits();
    unsafe { *buffer = b'-' };
    buffer = unsafe { buffer.add(usize::from(F::is_negative(bits))) };
    unsafe { *buffer = b'0' };
    unsafe { buffer.add(1) }
}

fn fmt<F: FloatTraits>(f: F) -> String {
    let mut b = [0u8; 4];
    let end = unsafe { write(f, b.as_mut_ptr()) };
    let len = unsafe { end.offset_from(b.as_ptr()) } as usize;
    String::from_utf8(b[..len].to_vec()).unwrap()
}

fn main() {
    println!("{} {} {} {}", fmt(-0.0f64), fmt(0.0f64), fmt(-0.0f32), fmt(1.5f32));
}
