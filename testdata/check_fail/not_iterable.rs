//~ E0277
struct Bag;
struct Counter(u32);
impl Iterator for Counter {
    type Item = u32;
    fn next(&mut self) -> Option<u32> {
        None
    }
}
struct Coll(Vec<u8>);
impl IntoIterator for Coll {
    type Item = u8;
    type IntoIter = std::vec::IntoIter<u8>;
    fn into_iter(self) -> Self::IntoIter {
        self.0.into_iter()
    }
}

fn main() {
    for _ in Bag {} // E0277: Bag is not an iterator
    for _ in 5 {} // E0277: {integer} is not an iterator
    for _ in Counter(0) {} // fine
    for _ in Coll(vec![1]) {} // fine
    for _ in 0..3 {} // fine
}
