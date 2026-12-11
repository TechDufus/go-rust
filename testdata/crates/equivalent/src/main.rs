use equivalent::{Comparable, Equivalent};
use std::cmp::Ordering;
use std::collections::BTreeMap;

#[derive(Debug, PartialEq, Eq, Hash, PartialOrd, Ord)]
struct Key {
    ns: String,
    id: u32,
}

struct KeyRef<'a> {
    ns: &'a str,
    id: u32,
}

impl Equivalent<Key> for KeyRef<'_> {
    fn equivalent(&self, key: &Key) -> bool {
        self.ns == key.ns && self.id == key.id
    }
}

impl Comparable<Key> for KeyRef<'_> {
    fn compare(&self, key: &Key) -> Ordering {
        self.ns.cmp(key.ns.as_str()).then(self.id.cmp(&key.id))
    }
}

fn find<'m, V>(items: &'m [(Key, V)], q: &impl Equivalent<Key>) -> Option<&'m V> {
    items.iter().find(|(k, _)| q.equivalent(k)).map(|(_, v)| v)
}

fn main() {
    let items = vec![
        (Key { ns: "a".into(), id: 1 }, "one"),
        (Key { ns: "b".into(), id: 2 }, "two"),
    ];
    println!("{:?}", find(&items, &KeyRef { ns: "b", id: 2 }));
    println!("{:?}", find(&items, &KeyRef { ns: "b", id: 3 }));
    let probe = KeyRef { ns: "a", id: 5 };
    println!("{:?}", probe.compare(&items[0].0));
    println!("{:?}", probe.compare(&items[1].0));
    println!("{}", "abc".equivalent(&String::from("abc")));
    println!("{}", String::from("abc").equivalent(&String::from("abd")));
    println!("{:?}", "b".compare(&String::from("a")));
    println!("{}", [1, 2][..].equivalent(&vec![1, 2]));
    let mut m = BTreeMap::new();
    for (k, v) in items {
        m.insert(k, v);
    }
    let found = m.iter().find(|(k, _)| KeyRef { ns: "a", id: 1 }.compare(k) == Ordering::Equal);
    println!("{:?}", found.map(|(k, v)| (k.id, *v)));
}
