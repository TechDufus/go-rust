// `x.clone()` with `x: &&T` copies the inner `&T` (`Clone for &T` meets the
// first probe step): a HashMap entry key of a `&i32` map (itertools unique).
use std::collections::hash_map::Entry;
use std::collections::HashMap;

fn uniq<'a>(xs: &'a [i32]) -> Vec<&'a i32> {
    let mut used: HashMap<&i32, ()> = HashMap::new();
    let mut out = Vec::new();
    for v in xs.iter() {
        if let Entry::Vacant(entry) = used.entry(v) {
            let elt = entry.key().clone();
            entry.insert(());
            out.push(elt);
        }
    }
    out
}

fn first_ref<'a>(m: &HashMap<&'a str, u8>, k: &str) -> Option<&'a str> {
    m.keys().find(|x| **x == k).map(|k| k.clone())
}

fn main() {
    println!("{:?}", uniq(&[3, 1, 3, 2, 1]));
    let r: &i32 = &5;
    let rr: &&i32 = &r;
    let c: &i32 = rr.clone();
    let d: i32 = (*rr).clone();
    println!("{} {}", c, d);
    let mut m = HashMap::new();
    m.insert("k", 1u8);
    println!("{:?}", first_ref(&m, "k"));
}
