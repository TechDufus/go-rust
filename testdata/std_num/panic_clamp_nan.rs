fn main() {
    println!("{}", 5.0f64.clamp(1.0, 3.0));
    let nan = f64::NAN;
    println!("{}", 5.0f64.clamp(nan, 3.0));
    println!("unreachable");
}
