use sha2::{Digest, Sha256, Sha512};

fn main() {
    for msg in ["", "abc", "hello go-rust", "The quick brown fox jumps over the lazy dog"] {
        let mut h256 = Sha256::new();
        h256.update(msg.as_bytes());
        let d256 = h256.finalize();
        let mut h512 = Sha512::new();
        h512.update(msg.as_bytes());
        let d512 = h512.finalize();
        println!("sha256({})={}", msg, hex::encode(d256));
        println!("sha512({})={}", msg, hex::encode(d512));
    }
}
