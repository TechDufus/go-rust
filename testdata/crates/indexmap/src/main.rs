use indexmap::{IndexMap, IndexSet};

fn main() {
    let mut m: IndexMap<&str, i32> = IndexMap::new();
    m.insert("zeta", 1);
    m.insert("alpha", 2);
    m.insert("mid", 3);
    *m.entry("alpha").or_insert(0) += 10;
    m.entry("new").or_insert(7);
    println!("{:?}", m);
    println!("{:?} {:?}", m.get_index(1), m.get_index_of("mid"));
    m.swap_remove("zeta");
    println!("{:?}", m.keys().collect::<Vec<_>>());
    m.shift_remove("mid");
    m.sort_keys();
    println!("{:?} {}", m, m.len());
    let s: IndexSet<u32> = [5, 3, 5, 1, 3].into_iter().collect();
    println!("{:?} {}", s, s.contains(&3));
}
