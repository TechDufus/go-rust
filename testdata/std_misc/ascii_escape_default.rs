// core::ascii::escape_default: the escape iterator per byte (aho-corasick's
// DebugByte), Display, ExactSizeIterator::len, collect and rev.
use std::fmt;

struct DebugByte(u8);

impl fmt::Debug for DebugByte {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        if self.0 == b' ' {
            return write!(f, "' '");
        }
        let mut bytes = [0u8; 10];
        let mut len = 0;
        for (i, mut b) in core::ascii::escape_default(self.0).enumerate() {
            if i >= 2 && b'a' <= b && b <= b'f' {
                b -= 32;
            }
            bytes[len] = b;
            len += 1;
        }
        write!(f, "{}", core::str::from_utf8(&bytes[..len]).unwrap())
    }
}

fn main() {
    for c in [b'a', b' ', b'\n', b'\t', b'\r', b'\\', b'\'', b'"', 0, 0x7f, 0xab, b'~'] {
        print!("{:?} ", DebugByte(c));
    }
    println!();
    let e = std::ascii::escape_default(0x9c);
    println!("{} {}", e, e.len());
    let s: String = std::ascii::escape_default(b'\n').map(|b| b as char).collect();
    println!("{:?}", s);
    let r: Vec<u8> = std::ascii::escape_default(0x01).rev().collect();
    println!("{:?}", r);
}
