// E0658: `Hasher::write_str` / `write_length_prefix` belong to the unstable
// `hasher_prefixfree_extras` feature, called on std's DefaultHasher or a user
// Hasher, or defined in an `impl Hasher`. An inherent method of the same name
// and the stable Hasher methods stay accepted.
use std::hash::{DefaultHasher, Hasher};

struct H(u64);
impl Hasher for H {
    fn finish(&self) -> u64 {
        self.0
    }
    fn write(&mut self, b: &[u8]) {
        self.0 += b.len() as u64;
    }
    fn write_str(&mut self, _s: &str) {
        self.0 += 1;
    }
}

struct Plain(u64);
impl Hasher for Plain {
    fn finish(&self) -> u64 {
        self.0
    }
    fn write(&mut self, b: &[u8]) {
        self.0 += b.len() as u64;
    }
}
impl Plain {
    fn write_str(&mut self, _s: &str) {}
}

fn main() {
    let mut d = DefaultHasher::new();
    d.write_u8(1);
    d.write_str("a");
    d.write_length_prefix(3);
    let mut h = H(0);
    h.write_str("x");
    let mut p = Plain(0);
    p.write_str("y");
    p.write_u32(2);
    println!("{} {} {}", d.finish(), h.finish(), p.finish());
}
