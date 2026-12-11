fn main() {
    let mut a = [0u8; 32];
    let mut b = [0u8; 32];
    let ra = getrandom::getrandom(&mut a);
    let rb = getrandom::getrandom(&mut b);
    println!("{:?} {:?}", ra, rb);
    println!("{} {}", a.len(), b.len());
    println!("{}", a != [0u8; 32]);
    println!("{}", a != b);

    let mut empty: [u8; 0] = [];
    println!("{:?}", getrandom::getrandom(&mut empty));

    let mut big = vec![0u8; 1 << 16];
    println!("{:?} {}", getrandom::getrandom(&mut big), big.len());
    let distinct = big.iter().collect::<std::collections::HashSet<_>>().len();
    println!("{}", distinct > 200);

    let mut word = [0u8; 8];
    getrandom::getrandom(&mut word).unwrap();
    println!("{}", u64::from_le_bytes(word) != u64::from_be_bytes(word) || word[0] == word[7]);

    let mut uninit = [std::mem::MaybeUninit::<u8>::uninit(); 16];
    let filled = getrandom::getrandom_uninit(&mut uninit).unwrap();
    println!("{}", filled.len());

    let e = getrandom::Error::UNSUPPORTED;
    println!("{}", e.code().get() >= 0x8000_0000);
    println!("{}", e);
}
