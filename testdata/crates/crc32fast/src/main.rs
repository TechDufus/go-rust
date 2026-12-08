fn main() { let mut h = crc32fast::Hasher::new(); h.update(b"The quick brown fox jumps over the lazy dog"); println!("{:08x}", h.finalize()); println!("{:08x}", crc32fast::hash(b"")); }
