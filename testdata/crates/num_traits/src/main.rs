use num_traits::{
    cast, checked_pow, clamp, one, pow, zero, Bounded, CheckedAdd, CheckedMul, Float, FromPrimitive, Num, NumCast,
    One, PrimInt, Saturating, Signed, ToPrimitive, Unsigned, WrappingAdd, Zero,
};

fn sum_all<T: Zero + Copy + std::ops::Add<Output = T>>(xs: &[T]) -> T {
    xs.iter().fold(T::zero(), |a, b| a + *b)
}

fn product<T: One + Copy + std::ops::Mul<Output = T>>(xs: &[T]) -> T {
    xs.iter().fold(T::one(), |a, b| a * *b)
}

fn describe<T: PrimInt>(x: T) -> String {
    format!("ones={} lz={} tz={} rev_ok={}", x.count_ones(), x.leading_zeros(), x.trailing_zeros(), x.swap_bytes().swap_bytes() == x)
}

fn main() {
    println!("{} {}", sum_all(&[1, 2, 3]), sum_all(&[1.5, 2.5]));
    println!("{} {}", product(&[2u8, 3, 4]), product::<f64>(&[]));
    println!("{} {} {}", zero::<i32>(), one::<f32>(), <u8 as Zero>::zero().is_zero());
    println!("{:?} {:?}", i32::from_str_radix("-ff", 16), <u8 as Num>::from_str_radix("300", 10).is_err());
    println!("{} {}", i8::min_value(), <u16 as Bounded>::max_value());
    println!("{:?} {:?}", 250u8.checked_add(10), CheckedAdd::checked_add(&200u8, &50));
    println!("{:?} {:?}", CheckedMul::checked_mul(&100u8, &3), checked_pow(2u32, 31));
    println!("{} {}", pow(3i64, 20), pow(2.0f64, 10));
    println!("{} {}", clamp(15, 0, 10), clamp(-1.5, -1.0, 1.0));
    println!("{:?} {:?} {:?}", cast::<f64, u8>(255.9), cast::<f64, u8>(256.0), cast::<i64, i16>(-40000));
    println!("{:?} {:?}", <u8 as NumCast>::from(77i32), 3.99f64.to_i32());
    println!("{:?} {:?}", u8::from_f64(12.7), i64::from_u64(u64::MAX));
    println!("{:?}", (-5i32).to_u32());
    println!("{} {} {}", (-7i32).abs(), (-7i32).signum(), (-7i32).is_negative());
    println!("{} {}", 7u32.is_zero(), <i8 as Signed>::abs_sub(&5, &9));
    println!("{}", WrappingAdd::wrapping_add(&250u8, &10));
    println!("{} {}", Saturating::saturating_sub(5u8, 10), 5i8.saturating_add(i8::MAX));
    println!("{}", describe(0b1011_0000u8));
    println!("{}", describe(1u64 << 40));
    let f = 2.5f64;
    println!("{} {} {} {}", f.floor(), Float::ceil(f), Float::powi(f, 3), Float::sqrt(16.0f64));
    println!("{} {} {}", f64::infinity(), Float::is_nan(f64::nan()), <f32 as Float>::epsilon() > 0.0);
    println!("{:?} {}", Float::max(1.0f32, 2.0), Float::mul_add(2.0f64, 3.0, 1.0));
    println!("{:?}", 10.5f32.integer_decode());
    fn is_unsigned<T: Unsigned>(_: T) -> bool {
        true
    }
    println!("{}", is_unsigned(3usize));
    println!("{}", 6u64.pow(3) + 17u64.rotate_left(60) % 11);
}
