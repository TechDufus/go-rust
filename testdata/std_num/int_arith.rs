macro_rules! check {
    ($t:ty) => {{
        let max = <$t>::MAX;
        let min = <$t>::MIN;
        println!("== {} bits={} min={} max={}", stringify!($t), <$t>::BITS, min, max);
        println!("checked_add {:?} {:?} {:?}", max.checked_add(1), min.checked_add(1), (1 as $t).checked_add(max));
        println!("checked_sub {:?} {:?} {:?}", min.checked_sub(1), max.checked_sub(1), (0 as $t).checked_sub(1));
        println!("checked_mul {:?} {:?} {:?}", max.checked_mul(2), (2 as $t).checked_mul(3), min.checked_mul(2));
        println!("checked_div {:?} {:?} {:?}", (7 as $t).checked_div(2), (7 as $t).checked_div(0), min.checked_div(1));
        println!("checked_rem {:?} {:?}", (7 as $t).checked_rem(4), (7 as $t).checked_rem(0));
        println!("wrapping_add {} {}", max.wrapping_add(1), min.wrapping_add(max));
        println!("wrapping_sub {} {}", min.wrapping_sub(1), (0 as $t).wrapping_sub(1));
        println!("wrapping_mul {} {}", max.wrapping_mul(max), max.wrapping_mul(2));
        println!("saturating_add {} {}", max.saturating_add(5), min.saturating_add(0));
        println!("saturating_sub {} {}", min.saturating_sub(5), (3 as $t).saturating_sub(1));
        println!("saturating_mul {} {}", max.saturating_mul(2), (3 as $t).saturating_mul(4));
        println!("overflowing_add {:?} {:?}", max.overflowing_add(1), (1 as $t).overflowing_add(1));
        println!("overflowing_sub {:?} {:?}", min.overflowing_sub(1), (5 as $t).overflowing_sub(1));
        println!("overflowing_mul {:?} {:?}", max.overflowing_mul(max), (5 as $t).overflowing_mul(3));
        println!("wrapping_neg {} overflowing_neg {:?} checked_neg {:?}", min.wrapping_neg(), (1 as $t).overflowing_neg(), (0 as $t).checked_neg());
        println!("pow {:?} {:?} {:?}", (2 as $t).checked_pow(3), (2 as $t).checked_pow(200), (1 as $t).checked_pow(u32::MAX));
        println!("wrapping_pow {} saturating_pow {}", (3 as $t).wrapping_pow(100), (3 as $t).saturating_pow(100));
        println!("overflowing_pow {:?}", (3 as $t).overflowing_pow(100));
        println!("shl {:?} {:?} {}", (1 as $t).checked_shl(3), (1 as $t).checked_shl(<$t>::BITS), (1 as $t).wrapping_shl(<$t>::BITS + 1));
        println!("shr {:?} {:?} {}", max.checked_shr(3), max.checked_shr(<$t>::BITS), max.wrapping_shr(<$t>::BITS + 2));
        println!("overflowing_shl {:?}", (1 as $t).overflowing_shl(<$t>::BITS + 1));
        println!("abs_diff {} {}", max.abs_diff(min), min.abs_diff(max));
        println!("div_euclid {} rem_euclid {}", (7 as $t).div_euclid(3), (7 as $t).rem_euclid(3));
        println!("count_ones {} {} {}", max.count_ones(), min.count_ones(), (0 as $t).count_zeros());
        println!("midpoint {}", (10 as $t).midpoint(20));
    }};
}

macro_rules! checku {
    ($t:ty) => {{
        let max = <$t>::MAX;
        println!("== {}", stringify!($t));
        println!("is_pow2 {} {} {}", (64 as $t).is_power_of_two(), (65 as $t).is_power_of_two(), (1 as $t).is_power_of_two());
        println!("pow2 {} {} {:?}", (5 as $t).next_power_of_two(), (1 as $t).next_power_of_two(), max.checked_next_power_of_two());
    }};
}

fn main() {
    checku!(u8);
    checku!(u16);
    checku!(u32);
    checku!(u64);
    checku!(u128);
    checku!(usize);
    check!(i8);
    check!(u8);
    check!(i16);
    check!(u16);
    check!(i32);
    check!(u32);
    check!(i64);
    check!(u64);
    check!(i128);
    check!(u128);
    check!(isize);
    check!(usize);

    // signed specifics
    println!("{:?} {:?}", i8::MIN.checked_abs(), (-5i8).checked_abs());
    println!("{:?} {:?}", i8::MIN.checked_neg(), 5i8.checked_neg());
    println!("{} {}", i8::MIN.wrapping_abs(), (-5i8).wrapping_abs());
    println!("{} {}", i8::MIN.saturating_abs(), i8::MIN.saturating_neg());
    println!("{:?} {:?}", i8::MIN.overflowing_abs(), (-3i8).overflowing_abs());
    println!("{} {}", i8::MIN.unsigned_abs(), i128::MIN.unsigned_abs());
    println!("{:?} {:?}", i8::MIN.checked_div(-1), i8::MIN.checked_rem(-1));
    println!("{} {}", i8::MIN.wrapping_div(-1), i8::MIN.wrapping_rem(-1));
    println!("{:?} {:?}", i8::MIN.overflowing_div(-1), i8::MIN.overflowing_rem(-1));
    println!("{} {}", i8::MIN.saturating_div(-1), (-7i8).saturating_div(2));
    println!("{:?} {:?}", i32::MIN.checked_div_euclid(-1), (-7i32).checked_rem_euclid(3));
    println!("{} {} {} {}", (-7i32).div_euclid(2), (-7i32).rem_euclid(2), (7i32).div_euclid(-2), (7i32).rem_euclid(-2));
    println!("{} {} {} {}", (-7i32).div_euclid(-2), (-7i32).rem_euclid(-2), -7 / 2, -7 % 2);
    println!("{} {}", i64::MIN.wrapping_div_euclid(-1), i64::MIN.wrapping_rem_euclid(-1));
    println!("{:?}", i64::MIN.overflowing_div_euclid(-1));
    println!("{} {}", i128::MIN.wrapping_div_euclid(-1), (-7i128).rem_euclid(3));
    println!("{} {} {}", (-5i32).signum(), 0i32.signum(), 9i64.signum());
    println!("{} {} {}", (-5i32).is_negative(), 0i32.is_positive(), 5u8 > 0);
    println!("{} {}", (-5i32).abs(), (5i32).abs());
    println!("{} {}", i32::MAX.abs(), (i32::MIN + 1).abs());

    // mixed-sign
    println!("{:?} {:?}", 5u8.checked_add_signed(-6), 5u8.checked_add_signed(-5));
    println!("{} {}", 250u8.wrapping_add_signed(10), 250u8.saturating_add_signed(10));
    println!("{} {}", 5u8.saturating_add_signed(-10), 5usize.wrapping_add_signed(-6) == usize::MAX);
    println!("{:?} {:?}", 5i8.checked_add_unsigned(200), 5i8.checked_sub_unsigned(200));
    println!("{} {}", 5i8.saturating_add_unsigned(200), 5i8.saturating_sub_unsigned(200));
    println!("{:?}", 5u32.overflowing_add_signed(-6));

    // unsigned specifics
    println!("{} {} {}", 7u32.div_ceil(2), 8u32.div_ceil(2), 0u32.div_ceil(5));
    println!("{} {}", 7u32.next_multiple_of(4), 8u32.next_multiple_of(4));
    println!("{} {}", 7u32.is_multiple_of(7), 7u32.is_multiple_of(2));
    println!("{} {}", 10u64.abs_diff(3), 3u64.abs_diff(10));
    println!("{} {}", 10i64.abs_diff(-3), (-3i64).abs_diff(10));
    println!("{}", 200u8.abs_diff(100));
    println!("{} {}", 17u8.midpoint(18), 255u8.midpoint(255));
    println!("{} {}", (-17i8).midpoint(-18), (-128i8).midpoint(127));
    println!("{} {}", (-3i32).midpoint(0), 3i32.midpoint(0));
}
