// char::try_from(u8) is the infallible blanket TryFrom over From<u8>;
// char::try_from(u32) checks the scalar range.
use std::convert::TryFrom;

fn main() {
    let b: u8 = 0x41;
    println!("{}", char::try_from(b).unwrap());
    let r = char::try_from(0xE9u8);
    println!("{:?}", r);
    println!("{:?} {:?}", char::try_from(0x1F600u32), char::try_from(0xD800u32).is_err());
    let c: char = b.into();
    println!("{} {}", c, char::from(0x7Au8));
}
