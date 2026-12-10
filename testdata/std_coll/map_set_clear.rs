// HashMap::clear / HashSet::clear, directly and through a &mut self field,
// then reuse of the emptied collections.
use std::collections::{HashMap, HashSet};

struct Cache {
    map: HashMap<u32, String>,
    seen: HashSet<u64>,
}

impl Cache {
    fn reset(&mut self) {
        self.map.clear();
        self.seen.clear();
    }
}

fn main() {
    let mut m: HashMap<String, u32> = HashMap::new();
    m.insert("a".to_string(), 1);
    m.insert("b".to_string(), 2);
    m.clear();
    println!("{} {}", m.len(), m.is_empty());
    m.insert("c".to_string(), 3);
    println!("{:?}", m);

    let mut c = Cache { map: HashMap::new(), seen: HashSet::new() };
    c.map.insert(1, "one".to_string());
    c.seen.insert(9);
    c.reset();
    println!("after reset {} {} {}", c.map.len(), c.seen.len(), c.seen.contains(&9));
    c.map.insert(2, "two".to_string());
    c.seen.insert(4);
    println!("{} {} {:?}", c.map.len(), c.seen.contains(&4), c.map.get(&2));
}
