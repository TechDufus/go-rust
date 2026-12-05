//~ noncode:1
#![deny(unused_imports)]
use std::collections::HashMap;
use std::collections::HashSet;
use std::io::Write;
#[allow(unused_imports)]
use std::collections::BTreeMap;
use std::cmp::Ordering;

fn main() {
    let s: HashSet<u8> = HashSet::new();
    let mut out = Vec::new();
    write!(out, "{}", s.len()).unwrap();
    let _ = 1.cmp(&2) == Ordering::Less;
}
