use rand_core::{RngCore, SeedableRng};
use rand_xorshift::XorShiftRng;

fn main() {
    let mut rng = XorShiftRng::seed_from_u64(42);
    for i in 0..8 {
        println!("u32[{}]={}", i, rng.next_u32());
    }
    for i in 0..4 {
        println!("u64[{}]={}", i, rng.next_u64());
    }
    let mut bytes = [0u8; 16];
    rng.fill_bytes(&mut bytes);
    println!("bytes={:?}", bytes);
}
