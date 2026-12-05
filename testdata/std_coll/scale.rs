use std::cmp::Reverse;
use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashMap, HashSet, VecDeque};

fn main() {
    const N: u64 = 100_000;
    let mut seed: u64 = 42;
    let mut next = move || {
        seed = seed * 48271 % 2147483647;
        seed
    };

    let mut hm: HashMap<u64, u64> = HashMap::new();
    let mut bm: BTreeMap<u64, u64> = BTreeMap::new();
    let mut bs: BTreeSet<u64> = BTreeSet::new();
    let mut hs: HashSet<u64> = HashSet::new();
    for i in 0..N {
        let k = next();
        hm.insert(k, i);
        bm.insert(k, i);
        bs.insert(k % 5000);
        hs.insert(k % 7000);
    }
    println!("{} {} {} {}", hm.len(), bm.len(), bs.len(), hs.len());
    let mut agree = true;
    for (k, v) in &bm {
        if hm.get(k) != Some(v) {
            agree = false;
        }
    }
    println!("{}", agree);
    let mut sum: u64 = 0;
    for (k, _) in bm.range(100_000_000..200_000_000) {
        sum += k % 1000;
    }
    println!("{}", sum);
    println!("{:?} {:?}", bm.first_key_value().map(|(k, _)| *k), bm.last_key_value().map(|(k, _)| *k));
    let ks: Vec<u64> = bm.keys().copied().take(50_000).collect();
    for k in &ks {
        bm.remove(k);
        hm.remove(k);
    }
    println!("{} {}", bm.len(), hm.len());
    while let Some((k, _)) = bm.pop_first() {
        if k > 400_000_000 {
            break;
        }
    }
    println!("{}", bm.len());

    let mut heap = BinaryHeap::new();
    for _ in 0..N {
        heap.push(Reverse(next()));
    }
    let mut last = 0;
    let mut ok = true;
    let mut popped = 0;
    while let Some(Reverse(x)) = heap.pop() {
        if x < last {
            ok = false;
        }
        last = x;
        popped += 1;
    }
    println!("{} {}", ok, popped);

    let mut dq = VecDeque::new();
    let mut total: u64 = 0;
    for i in 0..N * 2 {
        dq.push_back(i);
        if i % 3 == 0 {
            total += dq.pop_front().unwrap();
        }
        if i % 7 == 0 {
            dq.push_front(i);
        }
    }
    println!("{} {}", dq.len(), total);
}
