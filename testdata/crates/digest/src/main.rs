use digest::Digest;

fn hex_of<D: Digest>(data: &[u8]) -> String {
    D::digest(data).iter().map(|b| format!("{:02x}", b)).collect()
}

fn main() {
    println!("{}", hex_of::<sha2::Sha256>(b"abc"));
    println!("{}", hex_of::<sha1::Sha1>(b"abc"));
    let mut h = sha2::Sha512::new();
    h.update(b"a");
    h.update(b"bc");
    let out = h.finalize();
    println!("{} {:02x}{:02x}", out.len(), out[0], out[63]);
    let mut d: Box<dyn digest::DynDigest> = Box::new(sha2::Sha224::default());
    d.update(b"abc");
    println!("{} {:02x}", d.output_size(), d.finalize()[0]);
}
