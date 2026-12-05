use std::collections::{BTreeMap, HashMap, HashSet, LinkedList};

fn sorted_pairs<K: Ord + Clone, V: Clone>(m: &HashMap<K, V>) -> Vec<(K, V)> {
    let mut v: Vec<(K, V)> = m.iter().map(|(k, v)| (k.clone(), v.clone())).collect();
    v.sort_by(|a, b| a.0.cmp(&b.0));
    v
}

fn main() {
    let mut m: HashMap<i32, String> = HashMap::new();
    println!("{:?}", m.insert(1, "one".to_string()));
    println!("{:?}", m.insert(1, "uno".to_string()));
    println!("{:?}", m.insert(2, "two".to_string()));
    println!("{:?} {:?}", m.get(&1), m.get(&3));
    println!("{:?}", m.get_key_value(&2));
    println!("{:?}", m.remove_entry(&2));
    println!("{} {}", m.len(), m.is_empty());
    m.extend(vec![(10, "ten".to_string()), (20, "twenty".to_string())]);
    m.extend([(30, "thirty".to_string())]);
    println!("{:?}", sorted_pairs(&m));
    for (_, v) in m.iter_mut() {
        *v = format!("{}!", v);
    }
    for v in m.values_mut() {
        *v = format!("{}?", v);
    }
    println!("{:?}", sorted_pairs(&m));
    let mut ks: Vec<i32> = m.keys().copied().collect();
    ks.sort();
    println!("{:?}", ks);
    let mut vs: Vec<String> = m.values().cloned().collect();
    vs.sort();
    println!("{:?}", vs);
    let mut keys: Vec<i32> = m.clone().into_keys().collect();
    keys.sort_unstable();
    println!("{:?}", keys);
    let mut vals: Vec<String> = m.clone().into_values().collect();
    vals.sort();
    println!("{:?}", vals);
    let mut drained: Vec<(i32, String)> = m.drain().collect();
    drained.sort();
    println!("{:?} {}", drained.len(), m.len());
    m.insert(5, "five".to_string());
    m.clear();
    println!("{}", m.is_empty());

    let a: HashMap<&str, i32> = HashMap::from([("x", 1), ("y", 2)]);
    let b: HashMap<&str, i32> = [("y", 2), ("x", 1)].into_iter().collect();
    let c: HashMap<&str, i32> = [("y", 2), ("x", 3)].into_iter().collect();
    println!("{} {} {}", a == b, a == c, a != c);
    let z: HashMap<&str, i32> = a.keys().cloned().zip(vec![10, 20]).collect();
    println!("{}", z.len());
    println!("{}", z.values().sum::<i32>());
    println!("{:?}", a.iter().map(|(_, v)| v).max());
    println!("{:?}", a.iter().min_by_key(|(_, v)| **v));
    println!("{:?}", a.iter().find(|(_, v)| **v == 2).map(|(k, _)| *k));
    let doubled: BTreeMap<&str, i32> = a.iter().map(|(k, v)| (*k, v * 2)).collect();
    println!("{:?}", doubled);
    let cnt = a.iter().filter(|(_, v)| **v > 1).count();
    println!("{}", cnt);
    let tot: i32 = a.values().copied().sum();
    println!("{}", tot);
    println!("{}", a.get("x").map_or(-1, |v| *v));
    println!("{}", a.get("q").copied().unwrap_or(0));
    if let Some(&v) = a.get("y") {
        println!("{}", v);
    }
    let words: HashSet<&str> = a.keys().copied().collect();
    println!("{}", words.contains("x"));

    let mut counts = HashMap::new();
    for w in ["a", "b", "a"] {
        *counts.entry(w).or_insert(0) += 1;
    }
    let mut cv: Vec<_> = counts.iter().collect();
    cv.sort();
    println!("{:?}", cv);

    let mut u: HashMap<u8, u8> = HashMap::new();
    u.insert(250, 5);
    *u.get_mut(&250).unwrap() += 5;
    println!("{:?}", u);
    let d: HashMap<i32, i32> = Default::default();
    println!("{:?}", d);
    let mut r: BTreeMap<i32, i32> = BTreeMap::default();
    r.insert(-5, 1);
    r.insert(5, 2);
    r.insert(0, 3);
    println!("{:?} {:?}", r, r.get(&-5));
    println!("{:?}", r.iter().rev().collect::<Vec<_>>());
    println!("{:?}", r.into_iter().map(|(k, v)| k * v).collect::<Vec<_>>());

    let mut ll: LinkedList<&str> = LinkedList::new();
    ll.push_back("b");
    ll.push_back("c");
    ll.push_front("a");
    println!("{} {:?} {:?}", ll.len(), ll.front(), ll.back());
    println!("{:?}", ll.iter().collect::<Vec<_>>());
    println!("{:?} {:?}", ll.pop_front(), ll.pop_back());
    let mut l2: LinkedList<&str> = LinkedList::new();
    l2.push_back("x");
    ll.append(&mut l2);
    println!("{:?} {} {}", ll, l2.is_empty(), ll.contains(&"x"));
    if let Some(f) = ll.front_mut() {
        *f = "B";
    }
    for s in ll.iter_mut() {
        if *s == "x" {
            *s = "X";
        }
    }
    println!("{:?}", ll.into_iter().collect::<Vec<_>>());
}
