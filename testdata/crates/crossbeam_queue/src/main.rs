use crossbeam_queue::{ArrayQueue, SegQueue};
use std::sync::Arc;
use std::thread;

fn main() {
    let q = ArrayQueue::new(3);
    println!("{:?} {:?} {:?}", q.push(1), q.push(2), q.push(3));
    println!("{:?} {} {}", q.push(4), q.is_full(), q.len());
    println!("{:?} {:?}", q.pop(), q.force_push(5));
    println!("{:?} {:?} {:?} {:?}", q.pop(), q.pop(), q.pop(), q.pop());
    println!("{} {}", q.capacity(), q.is_empty());

    let sq = SegQueue::new();
    for i in 0..100 {
        sq.push(i);
    }
    println!("{} {:?}", sq.len(), sq.pop());
    let mut sum = 0;
    while let Some(v) = sq.pop() {
        sum += v;
    }
    println!("{} {}", sum, sq.is_empty());

    let shared = Arc::new(SegQueue::new());
    let hs: Vec<_> = (0..4)
        .map(|t| {
            let s = shared.clone();
            thread::spawn(move || {
                for i in 0..250 {
                    s.push(t * 1000 + i);
                }
            })
        })
        .collect();
    for h in hs {
        h.join().unwrap();
    }
    let mut v = Vec::new();
    while let Some(x) = shared.pop() {
        v.push(x);
    }
    v.sort();
    println!("{} {} {}", v.len(), v[0], v[v.len() - 1]);
    let aq: ArrayQueue<String> = ArrayQueue::new(2);
    aq.push("x".into()).unwrap();
    println!("{:?}", aq);
}
