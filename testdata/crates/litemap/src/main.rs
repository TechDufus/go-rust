use litemap::LiteMap;

fn main() {
    let mut m: LiteMap<u32, &str> = LiteMap::new_vec();
    m.insert(3, "c");
    m.insert(1, "a");
    m.insert(2, "b");
    println!("{:?} {:?} {}", m.get(&1), m.get(&9), m.len());
    println!("{:?}", m.iter().collect::<Vec<_>>());
    m.remove(&2);
    println!("{:?} {:?}", m.first(), m.last());
    let m2: LiteMap<&str, i32> = [("z", 26), ("a", 1)].into_iter().collect();
    println!("{:?}", m2.keys().collect::<Vec<_>>());
}
