use std::collections::HashMap;
use std::hash::{Hash, Hasher};
#[derive(PartialEq, Eq, Debug)]
struct K { id: u32, name: &'static str }
impl Hash for K {
    fn hash<H: Hasher>(&self, h: &mut H) { self.id.hash(h) }
}
#[derive(Debug)]
struct C { id: u32, cache: u32 }
impl PartialEq for C { fn eq(&self, o: &C) -> bool { self.id == o.id } }
impl Eq for C {}
impl Hash for C {
    fn hash<H: Hasher>(&self, h: &mut H) { self.id.hash(h) }
}
fn main() {
    let mut m = HashMap::new();
    m.insert(K { id: 1, name: "a" }, 1);
    m.insert(K { id: 1, name: "b" }, 2);
    println!("{}", m.len());
    let mut c = HashMap::new();
    c.insert(C { id: 1, cache: 5 }, 1);
    c.insert(C { id: 1, cache: 9 }, 2);
    println!("{} {:?}", c.len(), c.get(&C { id: 1, cache: 0 }));
}
