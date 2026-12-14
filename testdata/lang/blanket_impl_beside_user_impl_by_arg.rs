// A user impl of a generic trait beside a bounded blanket impl that also
// names the method (equivalent's `impl<Q: Ord, K: Borrow<Q>> Comparable<K>
// for Q`): the receiver does not meet the blanket's bounds, so the call
// takes the user impl, also when the argument is a `&&Key` that coerces
// (a `BTreeMap` iterator's key in a `find` closure).
use std::borrow::Borrow;
use std::cmp::Ordering;

trait Comparable<K: ?Sized> {
    fn compare(&self, key: &K) -> Ordering;
}

impl<Q: ?Sized, K: ?Sized> Comparable<K> for Q
where
    Q: Ord,
    K: Borrow<Q>,
{
    fn compare(&self, key: &K) -> Ordering {
        Ord::cmp(self, key.borrow())
    }
}

#[derive(PartialEq, Eq, PartialOrd, Ord)]
struct Key {
    ns: String,
    id: u32,
}

struct KeyRef<'a> {
    ns: &'a str,
    id: u32,
}

impl Comparable<Key> for KeyRef<'_> {
    fn compare(&self, key: &Key) -> Ordering {
        self.ns.cmp(key.ns.as_str()).then(self.id.cmp(&key.id))
    }
}

fn main() {
    let k = Key { ns: "a".to_string(), id: 2 };
    let probe = KeyRef { ns: "a", id: 5 };
    println!("{:?}", probe.compare(&k));
    println!("{:?}", KeyRef { ns: "a", id: 2 }.compare(&k));
    println!("{:?}", "b".compare(&String::from("a")));
    println!("{:?}", 3u8.compare(&3u8));
    let mut m = std::collections::BTreeMap::new();
    m.insert(Key { ns: "a".to_string(), id: 1 }, "one");
    m.insert(Key { ns: "b".to_string(), id: 2 }, "two");
    let found = m.iter().find(|(k, _)| KeyRef { ns: "b", id: 2 }.compare(k) == Ordering::Equal);
    println!("{:?}", found.map(|(k, v)| (k.id, *v)));
}
