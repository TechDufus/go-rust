use foldhash::{fast, quality, HashMap, HashMapExt, HashSet, HashSetExt};
use std::hash::{BuildHasher, Hash, Hasher};

fn hash_with<S: BuildHasher, T: Hash + ?Sized>(s: &S, v: &T) -> u64 {
    let mut h = s.build_hasher();
    v.hash(&mut h);
    h.finish()
}

fn main() {
    let f0 = fast::FixedState::default();
    let f1 = fast::FixedState::with_seed(1);
    let q0 = quality::FixedState::default();
    let q1 = quality::FixedState::with_seed(1);
    println!("{}", f0.hash_one("hello") == f0.hash_one("hello"));
    println!("{}", f0.hash_one("hello") != f0.hash_one("hellp"));
    println!("{}", f0.hash_one(42u64) != f1.hash_one(42u64));
    println!("{}", q0.hash_one(42u64) != q1.hash_one(42u64));
    println!("{}", hash_with(&q0, "abc") == q0.hash_one("abc"));
    println!("{}", f0.hash_one(1u32) != f0.hash_one(2u32));
    println!("{}", f0.hash_one((1u8, 2u8)) != f0.hash_one((2u8, 1u8)));
    let mut a = f0.build_hasher();
    a.write(b"abc");
    a.write_u32(7);
    let mut b = f0.build_hasher();
    b.write(b"abc");
    b.write_u32(7);
    println!("{}", a.finish() == b.finish());

    let mut m: HashMap<String, u32> = HashMap::new();
    for (i, w) in "the quick brown fox jumps over the lazy dog the end".split(' ').enumerate() {
        *m.entry(w.to_string()).or_insert(0) += i as u32;
    }
    let mut v: Vec<_> = m.iter().collect();
    v.sort();
    println!("{:?}", v);
    let mut s: HashSet<u64> = HashSet::with_capacity(8);
    for i in 0..50u64 {
        s.insert(i % 7);
    }
    let mut sv: Vec<_> = s.into_iter().collect();
    sv.sort();
    println!("{:?}", sv);

    let fixed = std::collections::HashMap::<u32, &str, _>::with_hasher(fast::FixedState::with_seed(9));
    println!("{}", fixed.len());
    let mut order: std::collections::HashMap<u32, u32, _> = std::collections::HashMap::with_hasher(fast::SeedableRandomState::fixed());
    for i in 0..5 {
        order.insert(i, i * i);
    }
    println!("{}", order.values().sum::<u32>());
}
