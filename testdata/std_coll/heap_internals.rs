use std::cmp::Reverse;
use std::collections::BinaryHeap;

fn main() {
    // The internal order of a binary heap is observable through iter,
    // Debug, into_vec and drain: it must match the standard library.
    let mut h = BinaryHeap::new();
    for x in [3, 1, 4, 1, 5, 9, 2, 6, 5, 3, 5] {
        h.push(x);
        println!("{:?}", h);
    }
    println!("{:?}", h.iter().collect::<Vec<_>>());
    println!("{:?}", h.peek());
    println!("{:?}", h.pop());
    println!("{:?}", h);
    println!("{:?}", h.pop());
    println!("{:?}", h);
    let v = h.clone().into_vec();
    println!("{:?}", v);
    println!("{:?}", h.clone().into_sorted_vec());

    let from = BinaryHeap::from(vec![2, 7, 1, 8, 2, 8, 1, 8, 2, 8]);
    println!("{:?}", from);
    let collected: BinaryHeap<_> = [10, 20, 30, 15, 25].into_iter().collect();
    println!("{:?}", collected);

    let mut e = BinaryHeap::from([5, 3, 8]);
    e.extend(vec![1, 9, 2, 7]);
    println!("{:?}", e);
    let mut f = BinaryHeap::from([4, 6]);
    f.append(&mut e);
    println!("{:?} {}", f, e.len());
    f.retain(|x| x % 2 == 0);
    println!("{:?}", f);
    let mut d: Vec<_> = f.drain().collect();
    d.sort();
    println!("{:?} {}", d, f.is_empty());

    let mut r: BinaryHeap<Reverse<u32>> = BinaryHeap::new();
    for x in [8, 3, 6, 1, 9] {
        r.push(Reverse(x));
    }
    println!("{:?}", r);
    println!("{:?}", r.pop());
    println!("{:?}", r.into_sorted_vec());

    let mut p = BinaryHeap::from([1, 5, 3]);
    if let Some(mut top) = p.peek_mut() {
        *top = 0;
    }
    println!("{:?}", p);
    println!("{:?}", p.pop());
    let mut tuples = BinaryHeap::new();
    tuples.push((2, "b"));
    tuples.push((2, "a"));
    tuples.push((7, "z"));
    println!("{:?}", tuples.into_sorted_vec());
    let mut owned = BinaryHeap::from(vec![1, 2, 3]);
    let total: i32 = owned.iter().sum();
    owned.clear();
    println!("{} {:?}", total, owned.peek());
    println!("{:?}", owned.pop());
}
