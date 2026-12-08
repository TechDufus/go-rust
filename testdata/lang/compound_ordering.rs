// Comparisons and orderings of compound values: tuples, Option, Result,
// arrays, derived and hand-written PartialOrd/Ord, and std uses of them
// (contains, sort, Iterator::max, Ord::max/min/clamp, cmp, partial_cmp).
use std::cmp::Ordering;


#[derive(Debug, PartialEq, Eq)]
struct Rev(i32);
impl PartialOrd for Rev {
    fn partial_cmp(&self, o: &Self) -> Option<Ordering> {
        Some(self.cmp(o))
    }
}
impl Ord for Rev {
    fn cmp(&self, o: &Self) -> Ordering {
        o.0.cmp(&self.0)
    }
}

#[derive(Debug, PartialEq, Eq, PartialOrd, Ord, Clone)]
enum E {
    A(u8),
    B { s: String },
}

fn user_ord() {
    let mut v = vec![Rev(1), Rev(3), Rev(2)];
    v.sort();
    println!("{:?} {:?} {:?}", v, Rev(1).max(Rev(5)), Rev(1).min(Rev(5)));
    let mut es = vec![E::B { s: "b".into() }, E::A(9), E::B { s: "a".into() }, E::A(1)];
    es.sort();
    println!("{:?}", es);
    println!("{:?} {:?}", E::A(1).cmp(&E::A(2)), es.iter().max());
    println!("{} {}", 5.clamp(1, 3), "m".clamp("a", "k"));
}

#[derive(Debug, Clone, PartialEq, PartialOrd)]
struct P {
    a: (i32, &'static str),
    b: Option<(u8, char)>,
}

fn main() {
    user_ord();
    let x = ("a", 1);
    let y = ("a", 2);
    println!("{} {} {} {}", x == y, x != y, x < y, x >= y);
    let v = vec![("b", 1), ("a", 3)];
    println!("{}", v.contains(&("a", 3)));
    println!("{:?}", v.iter().position(|p| *p == ("a", 3)));
    let o1 = Some((1, 'x'));
    let o2 = Some((1, 'y'));
    println!("{} {} {}", o1 == o2, o1 < o2, o1.max(o2) == o2);
    let arr1 = [(1, 2), (3, 4)];
    let arr2 = [(1, 2), (3, 5)];
    println!("{} {}", arr1 == arr2, arr1 < arr2);
    let p = P { a: (1, "z"), b: None };
    let q = P { a: (1, "z"), b: Some((0, 'a')) };
    println!("{} {} {}", p == q, p < q, p.clone() == p);
    let nested = ((1, (2, 3)), [4u8; 2]);
    println!("{}", nested == ((1, (2, 3)), [4, 4]));
    let mut pairs = vec![(2, "b"), (1, "z"), (2, "a")];
    pairs.sort();
    println!("{:?} {:?}", pairs, pairs.iter().max());
    let r1: Result<(i32, i32), String> = Ok((1, 2));
    println!("{}", r1 == Ok((1, 2)));
    let s1 = (String::from("k"), vec![1, 2]);
    let s2 = (String::from("k"), vec![1, 2]);
    println!("{} {}", s1 == s2, s1 <= s2);
    println!("{:?}", (1, 2).cmp(&(1, 3)));
    println!("{:?}", ("a", 2.0).partial_cmp(&("a", f64::NAN)));
}
