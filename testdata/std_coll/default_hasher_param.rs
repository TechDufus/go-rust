// A struct whose last type parameter defaults to RandomState, built through
// `impl<K, V> Map<K, V>` (Self carries the default) with `<_>::default()`
// as the hasher; RandomState from std::collections::hash_map.
use std::collections::hash_map::RandomState;
use std::hash::{BuildHasher, Hash, Hasher};

struct Map<K, V, S = RandomState> {
    items: Vec<(K, V)>,
    hasher: S,
}

impl<K, V> Map<K, V> {
    fn with_capacity(n: usize) -> Self {
        Self::with_capacity_and_hasher(n, <_>::default())
    }
}

impl<K, V, S> Map<K, V, S> {
    fn with_capacity_and_hasher(n: usize, hasher: S) -> Self {
        Map { items: Vec::with_capacity(n), hasher }
    }
    fn insert(&mut self, k: K, v: V) {
        self.items.push((k, v));
    }
}

impl<K: Hash, V, S: BuildHasher> Map<K, V, S> {
    fn same_hash(&self, a: &K, b: &K) -> bool {
        let mut h1 = self.hasher.build_hasher();
        a.hash(&mut h1);
        let mut h2 = self.hasher.build_hasher();
        b.hash(&mut h2);
        h1.finish() == h2.finish()
    }
}

fn main() {
    let mut m: Map<&str, i32> = Map::with_capacity(4);
    m.insert("a", 1);
    m.insert("b", 2);
    println!("{} {} {}", m.items.len(), m.same_hash(&"x", &"x"), m.items[1].1);
    let s = RandomState::new();
    let d: RandomState = Default::default();
    println!("{}", s.hash_one(5u8) == s.hash_one(5u8) && d.hash_one(1u8) == d.hash_one(1u8));
}
