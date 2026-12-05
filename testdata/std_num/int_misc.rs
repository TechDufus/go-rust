fn main() {
    // pow family
    println!("{} {} {}", 2i32.pow(10), 3u8.pow(5), (-2i64).pow(63));
    println!("{} {} {}", 10u64.pow(19), 0u32.pow(0), 7i8.pow(0));
    println!("{} {}", 2u128.pow(127), (-3i128).pow(3));
    println!("{} {}", 1i32.pow(1000), (-1i32).pow(1001));
    println!("{:?} {:?}", 10u64.checked_pow(20), 10u64.checked_pow(19));
    println!("{:?} {:?}", 2i8.checked_pow(7), (-2i8).checked_pow(7));
    println!("{} {}", 2u8.saturating_pow(9), (-2i8).saturating_pow(9));
    println!("{} {}", (-2i8).saturating_pow(8), 2i8.saturating_pow(8));
    println!("{} {}", 2u8.wrapping_pow(9), 3u32.wrapping_pow(40));
    println!("{:?}", 3u8.overflowing_pow(6));

    // isqrt and logs
    for n in [0u32, 1, 2, 3, 4, 8, 9, 15, 16, 17, 99, 100, 65535, 65536, u32::MAX] {
        print!("{} ", n.isqrt());
    }
    println!();
    println!("{} {}", u64::MAX.isqrt(), u128::MAX.isqrt());
    println!("{} {}", 1_000_000_000_000i64.isqrt(), i32::MAX.isqrt());
    println!("{:?} {:?}", (-4i32).checked_isqrt(), 17i32.checked_isqrt());
    for n in [1u32, 2, 3, 4, 7, 8, 9, 1000, u32::MAX] {
        print!("{}/{}/{} ", n.ilog2(), n.ilog10(), n.ilog(3));
    }
    println!();
    println!("{} {}", u128::MAX.ilog2(), u128::MAX.ilog10());
    println!("{} {}", i64::MAX.ilog2(), 1u64.ilog10());
    println!("{:?} {:?} {:?}", 0u32.checked_ilog2(), 0u32.checked_ilog10(), 5u32.checked_ilog(1));
    println!("{:?} {:?}", (-1i32).checked_ilog2(), 1000u32.checked_ilog(10));
    println!("{} {}", 255u8.ilog2(), 255u8.ilog10());

    // min / max / clamp
    println!("{} {} {}", 3.max(9), 3.min(9), 15.clamp(0, 10));
    println!("{} {}", (-5i32).clamp(-2, 2), 5u8.clamp(6, 9));
    println!("{} {}", std::cmp::max(2u64, 7), std::cmp::min(-1i8, 1));
    println!("{:?}", [3, 9, 1].iter().max());

    // constants
    println!("{} {} {}", i8::MIN, i16::MIN, i32::MIN);
    println!("{} {}", i64::MIN, i128::MIN);
    println!("{} {} {}", u8::MAX, u16::MAX, u32::MAX);
    println!("{} {}", u64::MAX, u128::MAX);
    println!("{} {}", isize::MAX, usize::MAX);
    println!("{} {} {}", u8::BITS, i64::BITS, u128::BITS);
    println!("{} {}", std::i32::MAX, std::u8::MIN);
    println!("{} {}", i32::max_value(), u8::min_value());
    println!("{}", u32::MAX as u64 + 1);
    println!("{}", (i32::MAX as i64 + 1) as i32);

    // from_str_radix / formatting round trip
    println!("{:?} {:?}", u8::from_str_radix("ff", 16), u8::from_str_radix("100", 16));
    println!("{:?} {:?}", i8::from_str_radix("-80", 16), i8::from_str_radix("80", 16));
    println!("{:?}", i128::from_str_radix("-zz", 36));
    println!("{:?}", u64::from_str_radix("1_0", 10).is_err());
    println!("{:?}", u32::from_str_radix("", 10).is_err());
    println!("{:x} {:o} {:b}", 3735928559u32, 511u16, 37u8);

    // arithmetic semantics
    println!("{} {} {} {}", 7 / 2, -7 / 2, 7 % 3, -7 % 3);
    println!("{} {} {} {}", 7i32 / -2, 7i32 % -3, i32::MIN / 2, i32::MAX % 10);
    println!("{} {}", u64::MAX / 3, u64::MAX % 1000);
    println!("{} {}", i128::MAX / 7, i128::MIN % 1000);
    println!("{}", (u64::MAX as u128 * u64::MAX as u128) % 1_000_000_007);
    println!("{}", (u32::MAX as u64) * (u32::MAX as u64));
    let big: u128 = 1 << 100;
    println!("{} {} {}", big, big * 3 / 7, big.wrapping_mul(big));
    println!("{:?} {:?}", big.checked_mul(big), big.checked_mul(1 << 27));
    println!("{}", i128::MAX.wrapping_add(1) == i128::MIN);
    println!("{}", (i128::MIN as f64));
    println!("{}", (u128::MAX as f64));
    println!("{} {}", 255u8 as i8, -1i64 as u128);
    println!("{} {}", 3000000000u32 as i32, -1i8 as u64);
    println!("{} {}", u128::MAX as u64, i128::MIN as i64);
    println!("{} {}", 65u8 as char, 'a' as u8);
    println!("{} {}", true as i32, false as u8);

    // sum / product / folds
    let v = [1u8, 2, 3, 4, 5];
    println!("{} {}", v.iter().map(|&x| x as u32).sum::<u32>(), v.iter().map(|&x| x as u64).product::<u64>());
    println!("{:?}", v.iter().try_fold(0u8, |a, &x| a.checked_add(x * 40)));
    println!("{:?}", v.iter().fold(0u8, |a, &x| a.wrapping_add(x * 60)));
    let mut fact: u128 = 1;
    for b in 1..=30u128 {
        fact *= b;
    }
    println!("{}", fact);
    let fib = |n: u32| -> u64 {
        let (mut a, mut b) = (0u64, 1u64);
        for _ in 0..n {
            let t = a.wrapping_add(b);
            a = b;
            b = t;
        }
        a
    };
    println!("{} {}", fib(50), fib(93));
    let mut l = 1u64;
    for b in 1..=20u64 {
        l = l * b / gcd(l, b);
    }
    println!("{}", l);
}

fn gcd(a: u64, b: u64) -> u64 {
    if b == 0 { a } else { gcd(b, a % b) }
}
