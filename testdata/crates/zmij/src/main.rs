fn main() {
    let mut b = zmij::Buffer::new();
    for f in [0.1f64, 1.0, 1.5e300, -0.0, 123456.789, 5e-324] {
        println!("{}", b.format(f));
    }
    println!("{}", b.format(3.14f32));
    println!("{}", b.format(f64::NAN));
    println!("{}", b.format(f64::INFINITY));
}
