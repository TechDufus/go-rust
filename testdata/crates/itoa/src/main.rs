fn main() { let mut b = itoa::Buffer::new(); for v in [0i64, -1, i64::MIN, 1234567890123] { println!("{}", b.format(v)); } println!("{}", b.format(u128::MAX)); }
