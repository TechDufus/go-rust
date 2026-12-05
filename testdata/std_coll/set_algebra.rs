use std::collections::{BTreeSet, HashSet};

fn sorted<T: Ord + Clone>(s: &HashSet<T>) -> Vec<T> {
    let mut v: Vec<T> = s.iter().cloned().collect();
    v.sort();
    v
}

fn main() {
    let a: HashSet<i32> = [1, 2, 3, 4, 5].into_iter().collect();
    let b: HashSet<i32> = HashSet::from([4, 5, 6, 7]);
    println!("{:?}", sorted(&a.union(&b).cloned().collect()));
    let mut i: Vec<_> = a.intersection(&b).collect();
    i.sort();
    println!("{:?}", i);
    let mut d: Vec<_> = a.difference(&b).copied().collect();
    d.sort();
    println!("{:?}", d);
    let mut sd: Vec<_> = a.symmetric_difference(&b).copied().collect();
    sd.sort();
    println!("{:?}", sd);
    println!("{:?}", sorted(&(&a | &b)));
    println!("{:?}", sorted(&(&a & &b)));
    println!("{:?}", sorted(&(&a - &b)));
    println!("{:?}", sorted(&(&a ^ &b)));
    println!("{} {} {}", a.is_subset(&b), a.is_disjoint(&b), a.is_superset(&HashSet::from([1, 2])));
    let c: HashSet<i32> = [1, 2].into();
    println!("{} {}", c.is_subset(&a), a.is_superset(&c));
    let e: HashSet<i32> = HashSet::new();
    println!("{} {:?}", e.is_empty(), e);

    let mut s = HashSet::new();
    println!("{} {} {}", s.insert("x"), s.insert("y"), s.insert("x"));
    println!("{} {}", s.len(), s.contains("y"));
    println!("{} {}", s.remove("y"), s.remove("y"));
    println!("{:?} {:?}", s.take("x"), s.take("x"));
    println!("{:?}", s.get("x"));
    s.extend(["p", "q", "r"]);
    s.retain(|w| *w != "q");
    let mut v: Vec<_> = s.iter().collect();
    v.sort();
    println!("{:?}", v);
    let mut dr: Vec<_> = s.drain().collect();
    dr.sort();
    println!("{:?} {}", dr, s.len());

    // BTreeSet algebra is ordered.
    let x: BTreeSet<u8> = [8, 3, 1, 2, 7, 4, 6, 5].into_iter().collect();
    let y: BTreeSet<u8> = [12, 5, 6, 11, 7, 8, 9, 10].iter().copied().collect();
    println!("{:?}", x.union(&y).collect::<Vec<_>>());
    println!("{:?}", x.intersection(&y).collect::<Vec<_>>());
    println!("{:?}", x.difference(&y).collect::<Vec<_>>());
    println!("{:?}", y.difference(&x).collect::<Vec<_>>());
    println!("{:?}", x.symmetric_difference(&y).collect::<Vec<_>>());
    println!("{:?}", &x | &y);
    println!("{:?}", &x & &y);
    println!("{:?}", &x - &y);
    println!("{:?}", &x ^ &y);
    println!("{}", x == BTreeSet::from([1, 2, 3, 4, 5, 6, 7, 8]));
    println!("{}", x < y);

    let words = ["apple", "banana", "cherry", "date"];
    let seen: HashSet<&str> = words.iter().copied().collect();
    let wanted = ["banana", "fig", "date", "grape"];
    let found: Vec<_> = wanted.iter().filter(|w| seen.contains(*w)).collect();
    let missing: Vec<_> = wanted.iter().filter(|w| !seen.contains(*w)).collect();
    println!("{:?} {:?}", found, missing);

    let pairs: HashSet<(i32, i32)> = [(1, 2), (2, 1), (1, 2), (3, 3)].into_iter().collect();
    println!("{}", pairs.len());
    println!("{}", pairs.contains(&(2, 1)));
    let strs: HashSet<String> = ["a", "b", "a"].iter().map(|s| s.to_string()).collect();
    println!("{} {}", strs.len(), strs.contains("a"));
}
