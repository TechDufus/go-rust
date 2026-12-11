use rand_chacha::rand_core::{RngCore, SeedableRng};
use rand_chacha::{ChaCha12Rng, ChaCha20Rng, ChaCha8Rng};

fn main() {
    let mut zero = ChaCha20Rng::from_seed([0u8; 32]);
    println!("{:#010x} {:#010x}", zero.next_u32(), zero.next_u32());
    println!("{:#018x}", zero.next_u64());
    println!("{}", zero.get_word_pos());

    let mut r = ChaCha20Rng::seed_from_u64(42);
    let v: Vec<u32> = (0..5).map(|_| r.next_u32()).collect();
    println!("{:?}", v);
    let mut buf = [0u8; 20];
    r.fill_bytes(&mut buf);
    println!("{:02x?}", buf);

    let mut r8 = ChaCha8Rng::seed_from_u64(7);
    let mut r12 = ChaCha12Rng::seed_from_u64(7);
    println!("{} {}", r8.next_u64(), r12.next_u64());
    println!("{}", r8.get_stream());
    r8.set_stream(5);
    println!("{} {}", r8.get_stream(), r8.next_u32());
    r8.set_word_pos(0);
    let a = r8.next_u32();
    r8.set_word_pos(0);
    println!("{}", a == r8.next_u32());

    let mut a = ChaCha20Rng::seed_from_u64(1);
    let mut b = a.clone();
    println!("{}", (0..100).all(|_| a.next_u32() == b.next_u32()));
    println!("{}", a == b);
    let seed = a.get_seed();
    println!("{:02x?}", &seed[..8]);
    let mut c = ChaCha20Rng::from_seed(seed);
    let mut d = ChaCha20Rng::from_rng(&mut c).unwrap();
    println!("{}", d.next_u32());
    let mut big = vec![0u8; 1000];
    d.fill_bytes(&mut big);
    println!("{}", big.iter().map(|b| *b as u32).sum::<u32>());
    let mut e = ChaCha20Rng::seed_from_u64(3);
    println!("{:?}", e.try_fill_bytes(&mut [0u8; 4]).is_ok());
}
