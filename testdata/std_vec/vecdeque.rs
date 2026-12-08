// VecDeque: both ends, indexing, rotation, iteration, conversion and Debug.
use std::collections::VecDeque;

fn total(q: &VecDeque<i32>) -> i32 {
    q.iter().sum()
}

fn main() {
    let mut d: VecDeque<i32> = VecDeque::new();
    println!("{:?} {} {:?}", d, d.is_empty(), d.front());
    d.push_back(1);
    d.push_back(2);
    d.push_front(0);
    d.push_front(-1);
    println!("{:?} {} {:?} {:?}", d, d.len(), d.front(), d.back());
    println!("{} {} {:?} {:?}", d[0], d[3], d.get(1), d.get(9));
    if let Some(f) = d.front_mut() {
        *f = -5;
    }
    if let Some(b) = d.back_mut() {
        *b *= 10;
    }
    d[1] = 7;
    println!("{:?} {}", d, total(&d));
    println!("{:?} {:?} {:?}", d.pop_front(), d.pop_back(), d);
    d.insert(1, 4);
    let (r0, r9) = (d.remove(0), d.remove(9));
    println!("{:?} {:?} {:?}", d, r0, r9);
    let mut q = VecDeque::from(vec![5, 6, 7, 8]);
    q.rotate_left(1);
    println!("{:?}", q);
    q.rotate_right(3);
    println!("{:?} {}", q, q.contains(&6));
    let rev: Vec<i32> = q.iter().rev().cloned().collect();
    println!("{:?}", rev);
    q.extend([9, 10]);
    q.retain(|x| x % 2 == 0);
    println!("{:?}", q);
    q.make_contiguous().sort_by(|a, b| b.cmp(a));
    println!("{:?}", q);
    let v: Vec<i32> = q.into_iter().collect();
    println!("{:?}", v);
    let mut w: VecDeque<String> = ["a", "b", "c"].iter().map(|s| s.to_string()).collect();
    while let Some(s) = w.pop_front() {
        print!("{}{} ", s, w.len());
    }
    println!();
    let mut t = VecDeque::with_capacity(4);
    for i in 0..6 {
        if t.len() == 3 {
            t.pop_front();
        }
        t.push_back(i);
    }
    println!("{:?} {:#?}", t, VecDeque::from([1]));
    t.truncate(1);
    t.clear();
    println!("{:?}", t);
}
