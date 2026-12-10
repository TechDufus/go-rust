// A HashMap keyed by Cow<str> (a user-level Hash impl delegating to str)
// finds entries by &str and by either Cow variant.
use std::borrow::Cow;
use std::borrow::Cow::{Borrowed as B, Owned as O};
use std::collections::HashMap;

fn main() {
    let mut map: HashMap<Cow<'static, str>, usize> = HashMap::new();
    map.insert(B("abc"), 50);
    map.insert(O("bcd".to_string()), 51);
    println!("{:?} {:?}", map.get("abc"), map.get("bcd"));
    println!("{:?} {:?}", map.get(&B("bcd")), map.get(&O("abc".to_string())));
}
