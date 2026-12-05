use std::collections::{BTreeMap, BinaryHeap, HashMap, HashSet, VecDeque};

fn main() {
    // Integer literals take the element type of the collection, so
    // arithmetic overflow behaves like the declared type.
    let mut m: HashMap<&str, u8> = HashMap::new();
    m.insert("a", 200);
    let v = m["a"];
    println!("{}", v as u32 + 100);
    println!("{}", (v / 2) * 2);

    let mut q: VecDeque<u8> = VecDeque::new();
    q.push_back(255);
    q.push_front(1);
    println!("{:?}", q);
    let s: u32 = q.iter().map(|&x| x as u32).sum();
    println!("{}", s);

    let h: BinaryHeap<i64> = BinaryHeap::from(vec![1, 2, 3]);
    println!("{:?}", h.peek().map(|x| x * 4_000_000_000));

    let mut b: BTreeMap<i8, i8> = BTreeMap::new();
    b.insert(-128, 127);
    b.insert(1, 1);
    println!("{:?}", b);
    println!("{:?}", b.range(-128..0).next());

    let set: HashSet<u64> = [1, 2, 3].into_iter().collect();
    let big: u64 = set.iter().map(|x| x << 40).sum();
    println!("{}", big);

    let mut counts: HashMap<char, u8> = HashMap::new();
    for _ in 0..256 {
        *counts.entry('x').or_insert(0) += 1;
    }
    println!("unreachable {:?}", counts);
}
