use std::collections::{HashMap, HashSet, BTreeMap, VecDeque, BinaryHeap, BTreeSet};
use std::cmp::Reverse;

fn main() {
    let text = "the cat the dog the end";
    let mut counts: HashMap<&str, i32> = HashMap::new();
    for w in text.split(' ') {
        *counts.entry(w).or_insert(0) += 1;
    }
    let mut keys: Vec<_> = counts.iter().collect();
    keys.sort();
    println!("{:?}", keys);
    println!("{}", counts["the"]);
    println!("{:?}", counts.get("cat"));
    println!("{:?}", counts.get("cow"));
    println!("{}", counts.contains_key("dog"));

    let mut bt = BTreeMap::new();
    bt.insert(3, "c");
    bt.insert(1, "a");
    bt.insert(2, "b");
    println!("{:?}", bt);
    for (k, v) in &bt {
        print!("{}={} ", k, v);
    }
    println!();
    if let Some(v) = bt.get_mut(&2) {
        *v = "B";
    }
    println!("{:?}", bt.first_key_value());
    println!("{:?}", bt.remove(&1));
    println!("{:?}", bt);

    let a: HashSet<i32> = [1, 2, 3, 4].iter().cloned().collect();
    let b: HashSet<i32> = [3, 4, 5].iter().cloned().collect();
    let mut inter: Vec<_> = a.intersection(&b).collect();
    inter.sort();
    println!("{:?}", inter);
    let mut uni: Vec<_> = a.union(&b).cloned().collect();
    uni.sort();
    println!("{:?}", uni);
    let bs: BTreeSet<char> = "hello".chars().collect();
    println!("{:?}", bs);

    let mut q = VecDeque::new();
    q.push_back(1);
    q.push_back(2);
    q.push_front(0);
    println!("{:?}", q);
    let front = q.pop_front();
    println!("{:?} {:?}", front, q.back());

    let mut heap = BinaryHeap::new();
    for x in [5, 1, 8, 3, 9, 2] {
        heap.push(x);
    }
    let mut out = vec![];
    while let Some(x) = heap.pop() {
        out.push(x);
    }
    println!("{:?}", out);
    let mut minheap = BinaryHeap::new();
    minheap.push(Reverse(5));
    minheap.push(Reverse(1));
    minheap.push(Reverse(3));
    println!("{:?}", minheap.pop().map(|Reverse(x)| x));
    println!("{}", minheap.len());

    let mut scores: HashMap<String, Vec<u32>> = HashMap::new();
    scores.entry("amy".to_string()).or_default().push(90);
    scores.entry("amy".to_string()).or_default().push(85);
    scores.entry("bob".to_string()).or_insert_with(Vec::new).push(70);
    let mut names: Vec<&String> = scores.keys().collect();
    names.sort();
    for n in names {
        println!("{} {:?}", n, scores[n]);
    }
    let m: HashMap<_, _> = vec![("x", 1), ("y", 2)].into_iter().collect();
    let mut pairs: Vec<_> = m.into_iter().collect();
    pairs.sort();
    println!("{:?}", pairs);
}
