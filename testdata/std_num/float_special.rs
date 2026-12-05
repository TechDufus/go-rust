fn main() {
    let nan = f64::NAN;
    let inf = f64::INFINITY;
    let vals = [0.0, -0.0, 1.0, -1.0, 0.5, 2.0, -2.0, 1e-310, 1e300, -1e300, 710.0, -746.0, 1.5707963267948966, 3.141592653589793, inf, -inf, nan];
    for &x in &vals {
        println!(
            "{:?}: sin={:?} cos={:?} tan={:?} exp={:?} ln={:?} sqrt={:?} cbrt={:?} atan={:?}",
            x,
            x.sin(),
            x.cos(),
            x.tan(),
            x.exp(),
            x.ln(),
            x.sqrt(),
            x.cbrt(),
            x.atan()
        );
    }
    for &x in &vals {
        println!(
            "{:?}: log2={:?} log10={:?} exp2={:?} asin={:?} acos={:?} sinh={:?} cosh={:?} tanh={:?}",
            x,
            x.log2(),
            x.log10(),
            x.exp2(),
            x.asin(),
            x.acos(),
            x.sinh(),
            x.cosh(),
            x.tanh()
        );
    }
    for &x in &vals {
        println!(
            "{:?}: asinh={:?} acosh={:?} atanh={:?} exp_m1={:?} ln_1p={:?} recip={:?} fract={:?}",
            x,
            x.asinh(),
            x.acosh(),
            x.atanh(),
            x.exp_m1(),
            x.ln_1p(),
            x.recip(),
            x.fract()
        );
    }
    let pows = [(0.0, -1.0), (-0.0, -1.0), (0.0, 0.0), (-8.0, 1.0 / 3.0), (-2.0, 3.0), (-2.0, 4.0), (-2.0, 0.5), (inf, 0.0), (1.0, nan), (nan, 0.0), (2.0, 1024.0), (2.0, -1075.0), (2.0, -1074.0), (10.0, 308.0), (10.0, -323.0), (0.5, 2000.0), (inf, -1.0), (-inf, 3.0), (-inf, 2.0), (2.0, inf), (0.5, inf), (-1.0, inf), (7.0, -3.0), (1.0000001, 1e9), (2.0, 0.5), (9.0, 0.5), (100.0, 2.5)];
    for &(x, y) in &pows {
        println!("pow({:?}, {:?}) = {:?}", x, y, x.powf(y));
    }
    let pis = [(2.0, 10), (2.0, -2), (0.0, 0), (0.0, -3), (-2.0, 3), (-0.5, 3), (1.1, 100), (f64::MAX, 2), (1e-200, 3), (inf, -1), (nan, 0), (3.0, 40)];
    for &(x, n) in &pis {
        println!("powi({:?}, {}) = {:?}", x, n, x.powi(n));
    }
    let atans = [(0.0, 0.0), (0.0, -0.0), (-0.0, 0.0), (-0.0, -0.0), (1.0, 0.0), (-1.0, 0.0), (0.0, -1.0), (-0.0, -1.0), (inf, inf), (inf, -inf), (-inf, inf), (1.0, inf), (1.0, -inf), (nan, 1.0), (1.0, 1.0), (-1.0, -1.0), (1e-300, 1e300), (3.0, -4.0)];
    for &(y, x) in &atans {
        println!("atan2({:?}, {:?}) = {:?}", y, x, y.atan2(x));
    }
    let hyps = [(3.0, 4.0), (0.0, 0.0), (inf, nan), (nan, 1.0), (1e300, 1e300), (1e-300, 1e-300), (-3.0, 4.0), (1e-320, 1e-320), (1.0, 1e-20)];
    for &(x, y) in &hyps {
        println!("hypot({:?}, {:?}) = {:?}", x, y, x.hypot(y));
    }
    let big_args = [1e10f64, 1e15, 1e22, 1e100, 1e300, 6.283185307179586, 355.0 / 113.0];
    for &x in &big_args {
        println!("{:?}: sin={:?} cos={:?} tan={:?}", x, x.sin(), x.cos(), x.tan());
    }
    println!("{:?} {:?}", f32::NAN.sin(), f32::INFINITY.exp());
    println!("{:?} {:?} {:?}", 0.0f32.ln(), (-1.0f32).sqrt(), f32::MAX.powi(2));
    println!("{:?} {:?}", 1e-45f32.sqrt(), 1e38f32.sqrt());
    println!("{:?} {:?}", 100f32.log10(), 8f32.log2());
    println!("{:?} {:?}", 10f32.powf(-3.0), 2f32.powf(0.5));
    println!("{:?} {:?}", 0.5f32.sin(), 1.5f32.atan2(2.5));
}
