fn main() { let mut b = ryu::Buffer::new(); for v in [0.1f64, 1e300, -2.5, 3.0, f64::MIN_POSITIVE] { println!("{}", b.format(v)); } println!("{}", b.format(1.5f32)); }
