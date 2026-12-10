// HashMap::remove by &key, by a str for String keys, and of missing keys.
use std::collections::HashMap;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
struct Id(u32);

fn main() {
    let mut m: HashMap<Id, String> = HashMap::new();
    for i in 0..5 {
        m.insert(Id(i), format!("v{}", i));
    }
    println!("{:?} {:?}", m.remove(&Id(2)), m.remove(&Id(2)));
    let k = Id(4);
    if let Some(v) = m.remove(&k) {
        println!("got {}", v);
    }
    let mut keys: Vec<_> = m.keys().copied().collect();
    keys.sort_by_key(|k| k.0);
    println!("{} {:?} {:?}", m.len(), keys, m.get(&Id(3)));
    let mut s: HashMap<String, u8> = HashMap::new();
    s.insert("a".to_string(), 1);
    s.insert("b".to_string(), 2);
    println!("{:?} {:?} {}", s.remove("a"), s.remove("zz"), s.len());
}
