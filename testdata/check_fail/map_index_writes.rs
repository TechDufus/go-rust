//~ E0594 E0596
use std::collections::{BTreeMap, HashMap};
fn main() {
    let mut m: HashMap<u32, u32> = HashMap::new();
    m[&1] = 2;
    m[&1] += 3;
    let mut b: BTreeMap<u32, u32> = BTreeMap::new();
    b[&1] = 2;
    let r = &mut m;
    r[&1] = 4;
    let _ = &mut m[&1];
    // fine: reads, get_mut, entry, Vec indexing
    let _ = m[&1];
    if let Some(x) = m.get_mut(&1) { *x = 5; }
    *m.entry(2).or_insert(0) += 1;
    let mut v = vec![1];
    v[0] = 2;
}
