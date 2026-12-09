// Derived Ord / PartialOrd on structs and enums: cmp, partial_cmp, max,
// cmp::min and sort follow field / variant order.
use std::cmp::Ordering;

#[derive(PartialEq, Eq, PartialOrd, Ord, Debug, Clone, Copy)]
struct P {
    x: i32,
    y: u8,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Debug)]
enum E {
    A(i32),
    B { s: String },
    C,
}

fn main() {
    let a = P { x: 1, y: 2 };
    let b = P { x: 1, y: 3 };
    println!("{:?} {:?} {:?}", a.cmp(&b), b.cmp(&a), a.cmp(&a));
    println!("{:?}", a.partial_cmp(&b));
    println!("{:?} {:?}", a.max(b), std::cmp::min(a, b));
    let es = [E::C, E::A(3), E::B { s: "x".into() }, E::A(1)];
    for i in 0..es.len() {
        for j in 0..es.len() {
            print!("{:?} ", es[i].cmp(&es[j]) == Ordering::Less);
        }
        println!();
    }
    let mut v = vec![b, a, P { x: 0, y: 9 }];
    v.sort();
    println!("{:?}", v);
}
