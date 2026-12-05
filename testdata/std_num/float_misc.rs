use std::cmp::Ordering;
use std::f64::consts;

fn main() {
    let nan = f64::NAN;
    let inf = f64::INFINITY;
    let ninf = f64::NEG_INFINITY;
    println!("{} {} {}", nan.is_nan(), inf.is_nan(), 1.0f64.is_nan());
    println!("{} {} {}", inf.is_infinite(), ninf.is_infinite(), nan.is_infinite());
    println!("{} {} {} {}", 1.0f64.is_finite(), inf.is_finite(), nan.is_finite(), 0.0f64.is_finite());
    println!("{} {} {} {}", 0.0f64.is_sign_positive(), (-0.0f64).is_sign_positive(), (-1.0f64).is_sign_negative(), nan.is_sign_positive());
    println!("{} {} {}", 1.0f64.is_normal(), 0.0f64.is_normal(), 1e-310f64.is_normal());
    println!("{} {}", 1e-310f64.is_subnormal(), f32::MIN_POSITIVE.is_normal());
    println!("{:?} {:?} {:?} {:?} {:?}", nan.classify(), inf.classify(), 0.0f64.classify(), 1e-310f64.classify(), 1.0f64.classify());
    println!("{} {} {}", nan == nan, nan != nan, nan < 1.0);
    println!("{} {}", 0.0f64 == -0.0f64, 0.0f64.to_bits() == (-0.0f64).to_bits());
    println!("{:?} {:?}", nan.partial_cmp(&1.0), 1.0f64.partial_cmp(&2.0));
    println!("{:?} {:?}", 1.0f64.total_cmp(&2.0), nan.total_cmp(&1.0));
    println!("{:?} {:?} {:?}", (-0.0f64).total_cmp(&0.0), (-nan).total_cmp(&ninf), 1.0f32.total_cmp(&1.0));
    println!("{:?}", inf.total_cmp(&nan));

    // min / max / clamp with NaN
    println!("{} {} {}", 1.0f64.min(2.0), 1.0f64.max(2.0), (-1.0f64).max(-2.0));
    println!("{} {} {} {}", nan.min(1.0), 1.0f64.min(nan), nan.max(1.0), 1.0f64.max(nan));
    println!("{} {}", nan.max(nan).is_nan(), inf.min(ninf));
    println!("{} {} {}", 5.0f64.clamp(1.0, 3.0), (-5.0f64).clamp(1.0, 3.0), 2.0f64.clamp(1.0, 3.0));
    println!("{} {}", nan.clamp(1.0, 3.0).is_nan(), inf.clamp(1.0, 3.0));
    println!("{} {}", 1.5f32.min(0.5), 1.5f32.max(2.5));
    let mut v = vec![3.5f64, -1.0, 2.25, 0.0, 10.0];
    v.sort_by(|a, b| a.partial_cmp(b).unwrap());
    println!("{:?}", v);
    v.sort_by(|a, b| b.total_cmp(a));
    println!("{:?}", v);
    println!("{:?}", v.iter().cloned().fold(f64::NEG_INFINITY, f64::max));
    println!("{:?}", v.iter().cloned().fold(f64::INFINITY, f64::min));
    println!("{:?}", v.iter().copied().max_by(|a, b| a.total_cmp(b)));
    let sum: f64 = v.iter().sum();
    let mean = sum / v.len() as f64;
    println!("{} {}", sum, mean);
    let var = v.iter().map(|x| (x - mean).powi(2)).sum::<f64>() / v.len() as f64;
    println!("{:.6} {:.6}", var, var.sqrt());

    // bits
    println!("{:#x} {:#x}", 1.0f64.to_bits(), (-2.5f64).to_bits());
    println!("{:#x} {:#x}", 1.0f32.to_bits(), (-2.5f32).to_bits());
    println!("{} {}", f64::from_bits(0x400921fb54442d18), f32::from_bits(0x40490fdb));
    println!("{} {}", f64::from_bits(1), f32::from_bits(1));
    println!("{} {}", f64::from_bits(0x7ff0000000000000), f64::from_bits(0xfff0000000000000));
    println!("{}", f64::from_bits(0x7ff8000000000000).is_nan());
    println!("{} {}", u64::MAX as f64, u64::MAX as f32);

    // constants
    println!("{} {} {}", consts::PI, consts::E, consts::TAU);
    println!("{} {} {}", consts::SQRT_2, consts::LN_2, consts::LN_10);
    println!("{} {} {}", consts::LOG2_E, consts::LOG10_E, consts::FRAC_1_SQRT_2);
    println!("{} {} {}", consts::FRAC_PI_2, consts::FRAC_PI_3, consts::FRAC_PI_4);
    println!("{} {} {}", consts::FRAC_PI_6, consts::FRAC_PI_8, consts::FRAC_1_PI);
    println!("{} {} {}", consts::FRAC_2_PI, consts::FRAC_2_SQRT_PI, consts::LOG2_10);
    println!("{} {}", std::f32::consts::PI, std::f32::consts::E);
    println!("{} {}", std::f32::consts::SQRT_2, std::f32::consts::LN_2);
    println!("{} {} {}", f64::MAX, f64::MIN, f64::MIN_POSITIVE);
    println!("{} {} {}", f32::MAX, f32::MIN, f32::MIN_POSITIVE);
    println!("{} {}", f64::EPSILON, f32::EPSILON);
    println!("{} {} {}", f64::INFINITY, f64::NEG_INFINITY, f64::NAN);
    println!("{} {}", f64::MANTISSA_DIGITS, f32::MANTISSA_DIGITS);
    println!("{} {} {}", f64::DIGITS, f64::MAX_10_EXP, f32::MIN_EXP);
    println!("{} {}", std::f64::MAX == f64::MAX, std::f64::EPSILON);

    // casts
    println!("{} {} {}", 3.99f64 as i32, -3.99f64 as i32, 3.5f64 as u8);
    println!("{} {} {}", 300.0f64 as u8, -5.0f64 as u8, 1e20f64 as i32);
    println!("{} {} {}", nan as i32, inf as i64, ninf as i64);
    println!("{} {}", f64::MAX as u128, -1.0f64 as u128);
    println!("{} {}", 1e40f64 as u128, 1e38f64 as i128);
    println!("{} {}", 255u8 as f32, i64::MAX as f64);
    println!("{} {}", 16777217i32 as f32, 9007199254740993i64 as f64);
    println!("{} {}", 0.1f32 as f64, 0.1f64 as f32);
    println!("{} {}", 1e300f64 as f32, 1e-300f64 as f32);
    println!("{} {}", f64::from(1.5f32), f64::from(7i32));
    println!("{} {}", f64::from(255u8), f32::from(65535u16));
    println!("{} {}", f64::from(u32::MAX), f64::from(true));

    // rounding helpers
    let round_to = |x: f64, d: i32| (x * 10f64.powi(d)).round() / 10f64.powi(d);
    println!("{} {} {}", round_to(3.14159, 2), round_to(2.675, 2), round_to(1234.5678, -2));
    println!("{}", (2.5f64).round() as i64 + (-2.5f64).round() as i64);
    println!("{}", (0.1f64 + 0.2f64 - 0.3f64).abs() < f64::EPSILON);
    println!("{:?} {:?}", 0.1f64 + 0.2f64, 0.1f32 + 0.2f32);
    println!("{:?} {:?} {:?}", 1.0f64, 1.5e300f64, 1e-5f64);
    println!("{} {} {}", 1e15f64, 1e16f64, 1.5e-7f64);
    println!("{:?} {:?} {:?}", 1e15f64, 1e16f64, 1.5e-7f64);
    println!("{} {}", 123456789.0f32, 0.000123f32);
    println!("{} {}", f32::MAX as f64, (f32::MAX as f64) * 2.0);
    println!("{:5}|{:<5}|{:^5}|{:>5}|{:05}", 1.5, 1.5, 1.5, 1.5, 1.5);
    println!("{:+} {:+} {:+.2}", 1.5, -1.5, 0.0);
    println!("{} {:?} {}", -0.0f64, -0.0f64, 0.0f64 * -1.0);
}
