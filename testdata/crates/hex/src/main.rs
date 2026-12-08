fn main() { let s = hex::encode([0xde, 0xad, 0xbe, 0xefu8]); println!("{}", s); println!("{:?}", hex::decode(&s).unwrap()); println!("{:?}", hex::decode("zz")); }
