use rand::rngs::StdRng;
use rand::seq::SliceRandom;
use rand::{Rng, SeedableRng};

fn main() {
    let mut r = StdRng::seed_from_u64(42);
    let a: u32 = r.gen();
    let b: f64 = r.gen();
    let c = r.gen_range(10..20);
    println!("{} {:.6} {}", a, b, c);
    let mut v: Vec<i32> = (1..=8).collect();
    v.shuffle(&mut r);
    println!("{:?}", v);
    println!("{:?}", v.choose(&mut r));
    let bools: Vec<bool> = (0..6).map(|_| r.gen_bool(0.5)).collect();
    println!("{:?}", bools);
    let bytes: [u8; 4] = r.gen();
    println!("{:?}", bytes);
}
