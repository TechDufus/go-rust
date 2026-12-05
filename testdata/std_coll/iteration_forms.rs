use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashMap, HashSet, VecDeque};

#[derive(Debug, Default, Clone, PartialEq)]
struct Registry {
    by_name: HashMap<String, Vec<u32>>,
    order: BTreeMap<u32, String>,
    seen: HashSet<String>,
    queue: VecDeque<u32>,
}

impl Registry {
    fn new() -> Self {
        Registry { by_name: HashMap::new(), order: BTreeMap::new(), seen: HashSet::new(), queue: VecDeque::new() }
    }
    fn add(&mut self, name: &str, id: u32) {
        self.by_name.entry(name.to_string()).or_default().push(id);
        self.order.insert(id, name.to_string());
        if self.seen.insert(name.to_string()) {
            self.queue.push_back(id);
        }
    }
}

fn main() {
    let mut m: BTreeMap<&str, i32> = BTreeMap::new();
    m.insert("b", 2);
    m.insert("a", 1);
    m.insert("c", 3);
    for (k, v) in &m {
        print!("{}{} ", k, v);
    }
    println!();
    for (_, v) in &mut m {
        *v *= 10;
    }
    for (k, v) in m.iter_mut() {
        if *k == "a" {
            *v += 1;
        }
    }
    for (k, v) in m.clone() {
        print!("{}{} ", k, v);
    }
    println!();
    for k in m.keys() {
        print!("{} ", k);
    }
    for v in m.values() {
        print!("{} ", v);
    }
    println!();
    let mut s: BTreeSet<i32> = BTreeSet::new();
    s.insert(3);
    s.insert(1);
    for x in &s {
        print!("{} ", x);
    }
    for x in s {
        print!("{} ", x * 2);
    }
    println!();
    let h: HashSet<i32> = HashSet::from([5]);
    for x in &h {
        println!("{}", x);
    }
    let dq: VecDeque<i32> = VecDeque::from([1, 2, 3]);
    for x in &dq {
        print!("{} ", x);
    }
    let mut dq2 = dq.clone();
    for x in &mut dq2 {
        *x += 100;
    }
    for x in dq2 {
        print!("{} ", x);
    }
    println!();
    let heap: BinaryHeap<i32> = BinaryHeap::from(vec![3, 1, 2]);
    let mut got: Vec<i32> = Vec::new();
    for x in &heap {
        got.push(*x);
    }
    got.sort();
    println!("{:?}", got);
    let mut got2: Vec<i32> = heap.into_iter().collect();
    got2.sort();
    println!("{:?}", got2);

    let v1: Vec<i32> = Vec::from(VecDeque::from([4, 5]));
    println!("{:?}", v1);
    let d: VecDeque<i32> = vec![6, 7].into();
    println!("{:?}", d);
    let bm: BTreeMap<i32, char> = [(2, 'b'), (1, 'a')].into();
    println!("{:?}", bm);
    let hs: HashSet<i32> = [1, 1, 2].into();
    println!("{}", hs.len());

    let mut r = Registry::new();
    r.add("x", 1);
    r.add("y", 2);
    r.add("x", 3);
    println!("{:?}", r.by_name["x"]);
    println!("{:?}", r.order);
    println!("{:?}", r.queue);
    let r2 = r.clone();
    r.add("z", 9);
    println!("{} {}", r == r2, r.seen.len());
    let dflt = Registry::default();
    println!("{:?}", dflt);

    let mut inferred = HashMap::new();
    inferred.insert(1, "a");
    inferred.insert(2, "b");
    let mut ks: Vec<_> = inferred.keys().collect();
    ks.sort();
    println!("{:?}", ks);
    let total: i32 = inferred.keys().sum();
    println!("{}", total);
    let lookup = |k: i32| inferred.get(&k).copied();
    println!("{:?} {:?}", lookup(1), lookup(5));
    let mut e: Vec<(i32, &str)> = inferred.into_iter().collect();
    e.sort();
    println!("{:?}", e);
}
