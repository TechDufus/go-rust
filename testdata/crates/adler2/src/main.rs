fn main() { let mut a = adler2::Adler32::new(); a.write_slice(b"Wikipedia"); println!("{:08x}", a.checksum()); }
