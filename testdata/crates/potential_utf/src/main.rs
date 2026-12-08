use potential_utf::{PotentialCodePoint, PotentialUtf8};

fn main() {
    let p = PotentialUtf8::from_str("héllo");
    println!("{:?} {}", p.as_bytes(), p.as_bytes().len());
    let bad = PotentialUtf8::from_bytes(b"a\xffb");
    println!("{:?}", bad.try_as_str().is_err());
    let c = PotentialCodePoint::from_char('é');
    println!("{:?} {:?}", c.try_to_char(), PotentialCodePoint::from_u24(0xD800).try_to_char().is_err());
    println!("{}", PotentialCodePoint::from_u24(0x110000).to_char_lossy() as u32);
}
