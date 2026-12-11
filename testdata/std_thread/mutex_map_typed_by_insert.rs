// A map created untyped inside `Mutex::new` / `Arc::new` takes its key and
// value types from a later `lock().unwrap().insert(..)`, also through
// `Arc::clone(&d)`.
use std::collections::BTreeMap;
use std::sync::{Arc, Mutex};

fn main() {
    let a = BTreeMap::new();
    let mut a2 = a;
    a2.insert(1u8, 2u16);
    let b = Mutex::new(BTreeMap::new());
    b.lock().unwrap().insert(3u8, 4u16);
    let c = Arc::new(Mutex::new(BTreeMap::new()));
    c.lock().unwrap().insert(5u8, 6u16);
    let d = Arc::new(Mutex::new(BTreeMap::new()));
    let d2 = Arc::clone(&d);
    d2.lock().unwrap().insert(7u8, 8u16);
    println!("{:?} {:?} {:?} {:?}", a2, b, c, d);
}
