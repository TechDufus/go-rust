// A user BuildHasher: std's provided `hash_one` (build_hasher, hash, finish),
// HashMap/HashSet::with_hasher / with_capacity_and_hasher taking it, and
// atomic fences (crossbeam, foldhash).
use std::collections::{HashMap, HashSet};
use std::hash::{BuildHasher, Hash, Hasher};
use std::sync::atomic::{self, Ordering};

struct Fnv(u64);
impl Hasher for Fnv {
    fn finish(&self) -> u64 {
        self.0
    }
    fn write(&mut self, bytes: &[u8]) {
        for b in bytes {
            self.0 ^= *b as u64;
            self.0 = self.0.wrapping_mul(0x100000001b3);
        }
    }
}

#[derive(Clone, Default)]
struct FnvState(u64);
impl BuildHasher for FnvState {
    type Hasher = Fnv;
    fn build_hasher(&self) -> Fnv {
        Fnv(0xcbf29ce484222325 ^ self.0)
    }
}

fn manual<S: BuildHasher, T: Hash>(s: &S, v: T) -> u64 {
    let mut h = s.build_hasher();
    v.hash(&mut h);
    h.finish()
}

fn main() {
    let s = FnvState(0);
    println!("{}", s.hash_one(7u32));
    println!("{}", s.hash_one("abc") == manual(&s, "abc"));
    println!("{}", FnvState(1).hash_one(7u32) != s.hash_one(7u32));

    let mut m: HashMap<&str, u32, FnvState> = HashMap::with_hasher(FnvState(3));
    m.insert("a", 1);
    m.insert("b", 2);
    *m.entry("a").or_insert(0) += 10;
    let mut kv: Vec<_> = m.iter().map(|(k, v)| (*k, *v)).collect();
    kv.sort();
    println!("{:?}", kv);

    let mut set = HashSet::<u8, _>::with_capacity_and_hasher(4, FnvState::default());
    for i in [3u8, 1, 3, 2] {
        set.insert(i);
    }
    let mut sv: Vec<_> = set.into_iter().collect();
    sv.sort();
    println!("{:?}", sv);

    atomic::fence(Ordering::SeqCst);
    atomic::compiler_fence(Ordering::Release);
    println!("fenced");
}
