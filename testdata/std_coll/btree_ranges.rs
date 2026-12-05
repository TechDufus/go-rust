use std::collections::{BTreeMap, BTreeSet};
use std::ops::Bound::{Excluded, Included, Unbounded};

fn main() {
    let mut m: BTreeMap<i32, &str> = BTreeMap::new();
    for (k, v) in [(5, "five"), (1, "one"), (9, "nine"), (3, "three"), (7, "seven"), (11, "eleven")] {
        m.insert(k, v);
    }
    println!("{:?}", m);
    println!("{:?}", m.range(3..9).collect::<Vec<_>>());
    println!("{:?}", m.range(3..=9).collect::<Vec<_>>());
    println!("{:?}", m.range(..5).collect::<Vec<_>>());
    println!("{:?}", m.range(8..).collect::<Vec<_>>());
    println!("{:?}", m.range(..).count());
    println!("{:?}", m.range((Excluded(3), Included(9))).map(|(k, _)| *k).collect::<Vec<_>>());
    println!("{:?}", m.range((Unbounded, Excluded(5))).map(|(k, _)| *k).collect::<Vec<_>>());
    println!("{:?}", m.range(4..4).next());
    println!("{:?}", m.range(..=7).next_back());
    println!("{:?}", m.range(6..).next());
    println!("{:?} {:?}", m.first_key_value(), m.last_key_value());
    for (_, v) in m.range_mut(5..=9) {
        *v = "mid";
    }
    println!("{:?}", m);

    println!("{:?}", m.pop_first());
    println!("{:?}", m.pop_last());
    println!("{} {:?}", m.len(), m.keys().collect::<Vec<_>>());
    println!("{:?}", m.iter().rev().map(|(k, v)| format!("{}={}", k, v)).collect::<Vec<_>>());
    println!("{:?}", m.values().cloned().collect::<Vec<&str>>());

    let mut hi = m.split_off(&7);
    println!("{:?} | {:?}", m, hi);
    hi.insert(100, "hundred");
    m.append(&mut hi);
    println!("{:?} {}", m, hi.len());
    println!("{:?}", m.get(&3));
    println!("{:?}", m.remove(&3));
    println!("{:?}", m.get(&3));
    if let Some(v) = m.get_mut(&5) {
        *v = "FIVE";
    }
    *m.entry(5).or_insert("x") = "five!";
    m.entry(6).or_insert("six");
    println!("{:?}", m);
    println!("{:?}", m.iter().next());
    println!("{:?}", m.iter().next_back());
    println!("{:?}", m.keys().rev().take(2).collect::<Vec<_>>());

    // Large map: many inserts, removals and range queries.
    let mut big: BTreeMap<u32, u32> = BTreeMap::new();
    let mut x: u64 = 12345;
    for i in 0..3000u32 {
        x = (x * 1103515245 + 12345) % 100000;
        big.insert(x as u32, i);
    }
    println!("{}", big.len());
    let first: Vec<_> = big.iter().take(3).collect();
    println!("{:?}", first);
    let s: u64 = big.range(20000..40000).map(|(k, _)| *k as u64).sum();
    println!("{}", s);
    let cnt = big.range(..=50000).count();
    println!("{}", cnt);
    let keys: Vec<u32> = big.keys().copied().filter(|k| k % 3 == 0).collect();
    for k in &keys {
        big.remove(k);
    }
    println!("{} {}", keys.len(), big.len());
    let sorted = big.keys().zip(big.keys().skip(1)).all(|(a, b)| a < b);
    println!("{}", sorted);
    println!("{:?}", big.last_key_value());

    let mut set: BTreeSet<i32> = [50, 10, 40, 20, 30].into_iter().collect();
    println!("{:?}", set);
    println!("{:?}", set.range(15..45).collect::<Vec<_>>());
    println!("{:?} {:?}", set.first(), set.last());
    println!("{:?}", set.range(..25).next_back());
    println!("{:?}", set.range(25..).next());
    println!("{:?} {:?}", set.pop_first(), set.pop_last());
    let high = set.split_off(&30);
    println!("{:?} {:?}", set, high);
}
