// Derived Ord::cmp / PartialOrd::partial_cmp on a struct with a field of a
// user-ordered type: fields compared in order through their own impls, the
// first non-Equal result short-circuiting (a later field is never compared).
use std::cmp::Ordering;

#[derive(PartialEq, Eq)]
struct Rev(i32);
impl PartialOrd for Rev {
    fn partial_cmp(&self, o: &Rev) -> Option<Ordering> {
        Some(self.cmp(o))
    }
}
impl Ord for Rev {
    fn cmp(&self, o: &Rev) -> Ordering {
        println!("Rev::cmp {} {}", self.0, o.0);
        o.0.cmp(&self.0)
    }
}

#[derive(PartialEq, Eq, PartialOrd, Ord)]
struct Key {
    a: u8,
    r: Rev,
    t: (i32, char),
}

#[derive(PartialEq, PartialOrd)]
struct F(f64, Rev);

fn main() {
    let x = Key { a: 1, r: Rev(5), t: (0, 'a') };
    let y = Key { a: 2, r: Rev(9), t: (0, 'a') };
    println!("{:?}", x.cmp(&y));
    let z = Key { a: 1, r: Rev(9), t: (0, 'a') };
    println!("{:?}", x.cmp(&z));
    let w = Key { a: 1, r: Rev(5), t: (1, 'a') };
    println!("{:?} {:?}", x.cmp(&w), x.partial_cmp(&w));
    println!("{:?}", F(f64::NAN, Rev(1)).partial_cmp(&F(1.0, Rev(2))));
    println!("{:?}", F(1.0, Rev(1)).partial_cmp(&F(1.0, Rev(2))));
}
