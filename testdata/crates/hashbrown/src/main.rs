use hashbrown::{HashMap, HashSet};

fn main() {
    let mut m: HashMap<String, u32> = HashMap::new();
    for w in "a b c a b a".split(' ') {
        *m.entry(w.to_string()).or_insert(0) += 1;
    }
    let mut v: Vec<_> = m.iter().map(|(k, v)| (k.clone(), *v)).collect();
    v.sort();
    println!("{:?} {}", v, m.len());
    println!("{:?} {:?}", m.get("a"), m.get("z"));
    m.retain(|_, c| *c > 1);
    let mut keys: Vec<_> = m.keys().cloned().collect();
    keys.sort();
    println!("{:?}", keys);
    let a: HashSet<i32> = (1..6).collect();
    let b: HashSet<i32> = (4..9).collect();
    let mut i: Vec<_> = a.intersection(&b).copied().collect();
    i.sort();
    let mut u: Vec<_> = a.union(&b).copied().collect();
    u.sort();
    println!("{:?} {:?}", i, u);
}
