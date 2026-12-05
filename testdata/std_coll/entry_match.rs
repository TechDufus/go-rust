use std::collections::btree_map;
use std::collections::hash_map::Entry;
use std::collections::{BTreeMap, HashMap};

#[derive(Debug, Default)]
struct Stats {
    hits: u32,
    names: Vec<String>,
}

fn bump(m: &mut HashMap<String, i32>, k: &str) -> &'static str {
    match m.entry(k.to_string()) {
        Entry::Occupied(mut e) => {
            *e.get_mut() += 10;
            "bumped"
        }
        Entry::Vacant(e) => {
            e.insert(1);
            "created"
        }
    }
}

fn main() {
    let mut m: HashMap<String, i32> = HashMap::new();
    println!("{}", bump(&mut m, "a"));
    println!("{}", bump(&mut m, "a"));
    println!("{}", bump(&mut m, "b"));
    let mut v: Vec<_> = m.iter().collect();
    v.sort();
    println!("{:?}", v);

    match m.entry("a".to_string()) {
        Entry::Occupied(e) => {
            println!("key={} val={}", e.key(), e.get());
            let old = e.remove();
            println!("removed {}", old);
        }
        Entry::Vacant(_) => println!("vacant"),
    }
    println!("{}", m.contains_key("a"));

    if let Entry::Vacant(e) = m.entry("z".to_string()) {
        println!("vacant key {}", e.key());
        let r = e.insert(5);
        *r += 1;
    }
    println!("{:?}", m.get("z"));

    if let Entry::Occupied(mut e) = m.entry("z".to_string()) {
        let old = e.insert(100);
        println!("old {} new {}", old, e.get());
        let v = e.into_mut();
        *v += 1;
    }
    println!("{:?}", m["z"]);

    // or_insert_with, or_insert_with_key, or_default, and_modify chains
    let mut s: HashMap<&str, Stats> = HashMap::new();
    s.entry("x").or_default().hits += 1;
    s.entry("x").or_default().hits += 1;
    s.entry("x").or_default().names.push("one".to_string());
    s.entry("y").or_insert_with(|| Stats { hits: 7, names: vec![] });
    s.entry("y").and_modify(|st| st.hits *= 2).or_default();
    let mut keys: Vec<_> = s.keys().copied().collect();
    keys.sort();
    for k in keys {
        println!("{} {:?}", k, s[k]);
    }

    let mut lens: HashMap<String, usize> = HashMap::new();
    let r = lens.entry("hello".to_string()).or_insert_with_key(|k| if *k == "hello" { 20 } else { 0 });
    *r += 1;
    println!("{:?}", lens);
    println!("{}", lens.entry("hello".to_string()).key());

    let mut counter: HashMap<char, u32> = HashMap::new();
    for ch in ['a', 'b', 'a', 'c', 'a', 'b'] {
        counter.entry(ch).and_modify(|n| *n += 1).or_insert(1);
    }
    let mut cv: Vec<_> = counter.into_iter().collect();
    cv.sort_by(|a, b| b.1.cmp(&a.1).then(a.0.cmp(&b.0)));
    println!("{:?}", cv);

    // BTreeMap entries
    let mut b: BTreeMap<u8, Vec<u8>> = BTreeMap::new();
    for i in 0..10u8 {
        b.entry(i % 3).or_default().push(i);
    }
    println!("{:?}", b);
    match b.entry(1) {
        btree_map::Entry::Occupied(e) => println!("occ {:?}", e.get()),
        btree_map::Entry::Vacant(_) => println!("vac"),
    }
    match b.entry(9) {
        btree_map::Entry::Occupied(_) => println!("occ"),
        btree_map::Entry::Vacant(e) => {
            e.insert(vec![9, 9]);
        }
    }
    if let btree_map::Entry::Occupied(e) = b.entry(0) {
        println!("{:?}", e.remove_entry());
    }
    println!("{:?}", b);
    let mut nested: BTreeMap<&str, BTreeMap<&str, i32>> = BTreeMap::new();
    *nested.entry("a").or_default().entry("x").or_insert(0) += 5;
    *nested.entry("a").or_default().entry("x").or_insert(0) += 5;
    *nested.entry("b").or_default().entry("y").or_insert(2) += 1;
    println!("{:?}", nested);
}
