fn main() {
    let mut a = adler::Adler32::new();
    a.write_slice(b"Wiki");
    a.write_slice(b"pedia");
    println!("{:08x}", a.checksum());
    println!("{:08x}", adler::adler32_slice(b"hello world"));
    let r = adler::adler32(&b"stream"[..]).unwrap();
    println!("{}", r);
}
