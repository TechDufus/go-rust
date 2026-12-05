use std::collections::{BTreeMap, HashMap, HashSet};

fn main() {
    let words = [
        "the", "quick", "brown", "fox", "jumps", "over", "the", "lazy", "dog", "the", "fox",
        "and", "the", "dog", "bark", "quick", "quick",
    ];
    let mut counts: HashMap<&str, usize> = HashMap::new();
    for w in words.iter() {
        *counts.entry(w).or_insert(0) += 1;
    }
    let mut pairs: Vec<(&str, usize)> = counts.iter().map(|(k, v)| (*k, *v)).collect();
    pairs.sort_by(|a, b| b.1.cmp(&a.1).then(a.0.cmp(b.0)));
    for (w, n) in &pairs {
        println!("{w}: {n}");
    }
    println!("distinct = {}", counts.len());
    println!("total = {}", counts.values().sum::<usize>());
    println!("max = {:?}", counts.values().max());
    println!("has fox: {}, has cat: {}", counts.contains_key("fox"), counts.contains_key("cat"));
    println!("get the = {:?}, get cat = {:?}", counts.get("the"), counts.get("cat"));

    // and_modify / or_insert
    let mut lens: HashMap<usize, Vec<String>> = HashMap::new();
    for w in words.iter() {
        lens.entry(counts[w]).or_default().push(w.to_string());
    }
    let mut keys: Vec<_> = lens.keys().copied().collect();
    keys.sort();
    for k in keys {
        let mut v = lens[&k].clone();
        v.sort();
        v.dedup();
        println!("{} -> {:?}", k, v);
    }

    let mut m: HashMap<String, i32> = HashMap::new();
    for (i, w) in words.iter().enumerate() {
        m.entry(w.to_string()).and_modify(|e| *e += i as i32).or_insert(i as i32);
    }
    let mut sorted: Vec<_> = m.into_iter().collect();
    sorted.sort();
    println!("{:?}", sorted);

    // BTreeMap for ordered output
    let mut bt: BTreeMap<&str, u32> = BTreeMap::new();
    for w in words {
        *bt.entry(w).or_insert(0) += 1;
    }
    println!("{:?}", bt);
    let firsts: HashSet<u32> = bt.values().map(|v| *v * 10).collect();
    let mut f: Vec<_> = firsts.into_iter().collect();
    f.sort();
    println!("{:?}", f);

    // removal and retain
    let mut c2 = counts.clone();
    println!("{:?}", c2.remove("the"));
    println!("{:?}", c2.remove("the"));
    c2.retain(|_, v| *v > 1);
    let mut left: Vec<_> = c2.into_iter().collect();
    left.sort();
    println!("{:?}", left);
    println!("{:?}", counts.get("the").copied().unwrap_or(0));
}
