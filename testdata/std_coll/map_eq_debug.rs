// Maps and sets compare by content (not insertion order) and print with
// Debug as `{k: v}` / `{x}`, BTreeMap in key order; tuples and derived
// PartialOrd compare as unordered when an element is NaN.
use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet};

#[derive(PartialEq, Debug)]
enum V {
    N(i32),
    O(HashMap<String, V>),
}

#[derive(PartialEq, PartialOrd, Debug)]
struct P(f64, f64);

fn main() {
    let mut a = HashMap::new();
    a.insert("x".to_string(), V::N(1));
    a.insert("y".to_string(), V::N(2));
    let mut b = HashMap::new();
    b.insert("y".to_string(), V::N(2));
    b.insert("x".to_string(), V::N(1));
    println!("{}", a == b);
    let mut c: HashMap<u8, u8> = HashMap::new();
    c.insert(1, 2);
    println!("{:?} {:?}", c, V::O(HashMap::new()));
    assert_eq!(V::O(a), V::O(b));

    let mut bm = BTreeMap::new();
    bm.insert(3u8, "three");
    bm.insert(1u8, "one");
    bm.insert(2u8, "two");
    println!("{:?}", bm);
    println!("{:#?}", bm);
    let bs: BTreeSet<&str> = ["b", "c", "a"].into_iter().collect();
    println!("{:?}", bs);
    let mut hs = HashSet::new();
    hs.insert(5u32);
    println!("{:?}", hs);

    let n = f64::NAN;
    println!("{:?} {} {}", (n, 1.0).partial_cmp(&(1.0, 1.0)), (n, 1.0) <= (1.0, 1.0), (1.0, n) >= (1.0, n));
    println!("{:?} {} {}", P(1.0, n).partial_cmp(&P(1.0, 2.0)), P(1.0, n) < P(1.0, 2.0), P(0.5, n) < P(1.0, 2.0));
}
