// `let mut m = Map::new();` with `struct Map<K, V, S = Vec<(K, V)>>` and nothing
// written: K and V come from later uses (literal arguments of `m.try_insert(..)`,
// or `m.into()` flowing into a type with `impl From<Map<u8, String>>`), and S
// falls back to its default so `S::EMPTY` resolves (litemap / icu_locale_core).
use std::marker::PhantomData;

trait StoreConstEmpty<K, V> {
    const EMPTY: Self;
}
impl<K, V> StoreConstEmpty<K, V> for Vec<(K, V)> {
    const EMPTY: Vec<(K, V)> = Vec::new();
}

#[derive(Debug)]
struct Map<K, V, S = Vec<(K, V)>> {
    values: S,
    _k: PhantomData<K>,
    _v: PhantomData<V>,
}

impl<K, V, S> Map<K, V, S>
where
    S: StoreConstEmpty<K, V>,
{
    const fn new() -> Self {
        Self { values: S::EMPTY, _k: PhantomData, _v: PhantomData }
    }
}

impl<K: PartialEq, V> Map<K, V, Vec<(K, V)>> {
    fn try_insert(&mut self, k: K, v: V) -> Option<(K, V)> {
        if self.values.iter().any(|(x, _)| *x == k) {
            return Some((k, v));
        }
        self.values.push((k, v));
        None
    }
}

#[derive(Debug)]
struct Fields(Map<u8, String>);

impl From<Map<u8, String>> for Fields {
    fn from(m: Map<u8, String>) -> Self {
        Fields(m)
    }
}

fn build(keys: &[u8]) -> Fields {
    let mut tfields = Map::new();
    for k in keys {
        if tfields.try_insert(*k, format!("v{}", k)).is_some() {
            println!("dup {}", k);
        }
    }
    tfields.into()
}

fn main() {
    let f = build(&[3, 1, 3]);
    println!("{:?}", f.0.values);
    let mut m = Map::new();
    m.try_insert("a", 1i64);
    println!("{:?}", m.values);
}
