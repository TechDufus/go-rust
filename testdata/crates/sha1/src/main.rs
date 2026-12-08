use sha1::{Digest, Sha1};

fn main() {
    for msg in ["", "abc", "hello go-rust", "The quick brown fox jumps over the lazy dog"] {
        let mut h = Sha1::new();
        h.update(msg.as_bytes());
        println!("sha1({})={}", msg, hex::encode(h.finalize()));
    }
}
