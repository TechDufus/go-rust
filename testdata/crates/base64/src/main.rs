use base64::{engine::general_purpose::STANDARD, Engine as _};
fn main() { let e = STANDARD.encode(b"hello gorust \x00\xff"); println!("{}", e); println!("{:?}", STANDARD.decode(&e).unwrap()); println!("{:?}", STANDARD.decode("!!").is_err()); }
