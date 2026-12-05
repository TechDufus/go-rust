use std::f64::consts::{E, FRAC_PI_2, FRAC_PI_4, LN_2, PI, SQRT_2, TAU};

fn main() {
    // exactly rounded operations
    println!("{} {} {}", 2.0f64.sqrt(), 144.0f64.sqrt(), 0.0f64.sqrt());
    println!("{} {}", (-1.0f64).sqrt().is_nan(), f64::INFINITY.sqrt());
    println!("{} {}", 2.0f32.sqrt(), 10.0f32.sqrt());
    println!("{} {} {}", 27.0f64.cbrt(), (-8.0f64).cbrt(), 2.0f64.cbrt() > 1.259 && 2.0f64.cbrt() < 1.26);
    println!("{} {} {} {}", 2.5f64.floor(), (-2.5f64).floor(), 2.5f64.ceil(), (-2.5f64).ceil());
    println!("{} {} {} {}", 2.5f64.round(), (-2.5f64).round(), 3.5f64.round(), 0.4f64.round());
    println!("{} {} {} {}", 2.5f64.round_ties_even(), 3.5f64.round_ties_even(), (-2.5f64).round_ties_even(), 2.6f64.round_ties_even());
    println!("{} {} {}", 2.7f64.trunc(), (-2.7f64).trunc(), 1e20f64.trunc());
    println!("{:?} {:?} {:?}", 2.75f64.fract(), (-2.75f64).fract(), 5.0f64.fract());
    println!("{} {} {}", (-3.5f64).abs(), 3.5f64.abs(), (-0.0f64).abs());
    println!("{} {} {} {}", 2.0f64.powi(10), 2.0f64.powi(-2), 1.1f64.powi(3), (-2.0f64).powi(3));
    println!("{} {} {}", 0.0f64.powi(0), 0.0f64.powi(-1), 10.0f64.powi(15));
    println!("{} {}", 1.5f32.powi(4), 3.0f32.powi(-3));
    println!("{} {} {}", 2.0f64.powf(0.5) == SQRT_2, 8.0f64.powf(1.0 / 3.0), 2.0f64.powf(10.0));
    println!("{} {}", 4.0f64.powf(0.5), 0.0f64.powf(0.0));
    println!("{} {} {}", 3.0f64.hypot(4.0), 5.0f64.hypot(12.0), 1.0f64.hypot(1.0));
    println!("{} {}", 2.0f64.mul_add(3.0, 4.0), 0.1f64.mul_add(10.0, -1.0));
    println!("{} {} {}", 4.0f64.recip(), 0.0f64.recip(), (-0.0f64).recip());
    println!("{} {}", 180.0f64.to_radians() == PI, PI.to_degrees());
    println!("{} {}", 90.0f64.to_radians() == FRAC_PI_2, 45.0f64.to_radians() == FRAC_PI_4);
    println!("{} {}", 1.0f32.to_degrees(), 180.0f32.to_radians());
    println!("{} {} {}", 5.5f64.rem_euclid(2.0), (-5.5f64).rem_euclid(2.0), 5.5f64.rem_euclid(-2.0));
    println!("{} {} {}", 5.5f64.div_euclid(2.0), (-5.5f64).div_euclid(2.0), 5.5f64.div_euclid(-2.0));
    println!("{} {}", 7.5f64 % 2.0, -7.5f64 % 2.0);
    println!("{} {}", 7.0f64.copysign(-1.0), (-7.0f64).copysign(1.0));
    println!("{} {} {}", 3.0f64.signum(), (-3.0f64).signum(), 0.0f64.signum());
    println!("{} {}", (-0.0f64).signum(), f64::NAN.signum().is_nan());
    println!("{:?} {:?}", 1.0f64.atan2(1.0) == FRAC_PI_4, (-1.0f64).atan2(-1.0) < 0.0);

    // transcendental functions at limited precision
    println!("{:.6} {:.6} {:.6}", 1.0f64.sin(), 1.0f64.cos(), 1.0f64.tan());
    println!("{:.6} {:.6} {:.6}", 0.5f64.asin(), 0.5f64.acos(), 0.5f64.atan());
    println!("{:.6} {:.6} {:.6}", 1.0f64.sinh(), 1.0f64.cosh(), 1.0f64.tanh());
    println!("{:.6} {:.6} {:.6}", 1.0f64.asinh(), 2.0f64.acosh(), 0.5f64.atanh());
    println!("{:.6} {:.6} {:.6}", 1.0f64.exp(), 2.0f64.exp2(), 1e-10f64.exp_m1());
    println!("{:.6} {:.6} {:.6}", E.ln(), 8.0f64.log2(), 1000.0f64.log10());
    println!("{:.6} {:.6}", 100.0f64.log(10.0), 8.0f64.log(2.0));
    println!("{:.9} {:.9}", 1e-10f64.ln_1p(), LN_2);
    println!("{:.6} {:.6}", PI.sin().abs() < 1e-15, TAU.cos());
    let (s, c) = 0.5f64.sin_cos();
    println!("{:.6} {:.6}", s, c);
    println!("{} {}", 1000.0f64.log10(), 1e15f64.log10());
    println!("{} {} {}", 8.0f64.log2(), 1024.0f64.log2(), 0.5f64.log2());
    println!("{} {}", 1.0f64.ln(), 0.0f64.ln());
    println!("{} {}", (-1.0f64).ln().is_nan(), f64::INFINITY.ln());
    println!("{} {} {}", 0.0f64.exp(), 1.0f64.exp(), (-1000.0f64).exp());
    println!("{:.5} {:.5}", 1.0f32.sin(), 2.0f32.ln());
    println!("{} {}", 1.0f32.exp(), 0.5f32.cos());
    println!("{:.3e} {:e}", 12345.6789f64, 0.00012f64);
    println!("{:?} {:?} {:?}", 1.0e10f64, 1.0e-10f64, 123456789012345680.0f64);
    println!("{} {} {}", 1.0e10f64, 1.0e-10f64, 123456789012345680.0f64);
    println!("{} {}", f64::MAX, f64::MIN_POSITIVE);
    println!("{} {}", f32::MAX, f32::MIN_POSITIVE);
    println!("{:?} {:?}", f64::EPSILON, f32::EPSILON);
    println!("{} {}", 1.0f64 / 3.0, 1.0f32 / 3.0);
    println!("{} {}", 0.1 + 0.2, 0.1f32 + 0.2f32);
    println!("{} {}", 100.0f32 * 1.1, 16777216.0f32 + 1.0);
    println!("{} {}", 2.0f32.powf(0.5), 1e10f32);
    println!("{} {}", PI as f32, E as f32);
    println!("{} {}", (PI as f32) as f64, 0.1f32 as f64);
    println!("{:.3} {:.0} {:.1}", 2.0005f64, 0.5f64, 0.25f64);
    println!("{:.0} {:.0} {:.0} {:.0}", 1.5f64, 2.5f64, 3.5f64, -0.5f64);
    println!("{:8.3}|{:<8.2}|{:+.1}|{:08.2}", PI, E, 1.25f64, -3.14159f64);

    // exact transcendental identities
    println!("{}", (0.0f64).sin());
    println!("{}", (0.0f64).cos());
    println!("{}", (0.0f64).tan());
    println!("{} {}", 1.0f64.atan() * 4.0 == PI, (1.0f64).exp() == E);
    println!("{}", SQRT_2 * SQRT_2);
}
