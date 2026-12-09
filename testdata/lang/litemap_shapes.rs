// Shapes litemap relies on: impl params bound only through an associated
// type binding (`impl<K, V, I: Iterator<Item = (K, V)>> Iterator for Keys<I>`),
// `&mut V` with V = &str kept as a pointer (mem::replace through it), and
// slice patterns through `&mut [T]` binding elements as `&mut T`.
struct Keys<I> {
    iter: I,
}

impl<K, V, I: Iterator<Item = (K, V)>> Iterator for Keys<I> {
    type Item = K;
    fn next(&mut self) -> Option<Self::Item> {
        self.iter.next().map(|kv| kv.0)
    }
}

struct Map<K, V> {
    pairs: Vec<(K, V)>,
}

impl<K: PartialEq, V> Map<K, V> {
    fn get_mut(&mut self, i: usize) -> Option<(&K, &mut V)> {
        self.pairs.get_mut(i).map(|(k, v)| (&*k, v))
    }
    fn replace(&mut self, i: usize, value: V) -> Option<V> {
        let slot = self.get_mut(i)?;
        Some(std::mem::replace(slot.1, value))
    }
}

fn shapes() {
    let ks: Vec<&str> = Keys { iter: vec![("a", 1), ("b", 2)].into_iter() }.collect();
    println!("{:?}", ks);
    let mut m = Map { pairs: vec![(1u32, "one"), (2, "two")] };
    println!("{:?} {:?}", m.replace(1, "TWO"), m.replace(5, "x"));
    println!("{:?}", m.pairs);
}
fn dedup<K: Eq, V>(v: &mut [(K, V)]) -> (&mut [(K, V)], &mut [(K, V)]) {
    if v.len() <= 1 {
        return (v, &mut []);
    }
    let mut read_idx: usize = 1;
    let mut write_idx: usize = 1;
    while let Some((before_read, [read, ..])) = v.split_at_mut_checked(read_idx) {
        let prev_write = &mut before_read[write_idx - 1];
        if read.0 == prev_write.0 {
            core::mem::swap(read, prev_write);
        } else {
            if let Some(write) = before_read.get_mut(write_idx) {
                core::mem::swap(read, write);
            }
            write_idx += 1;
        }
        read_idx += 1;
    }
    v.split_at_mut(write_idx)
}

fn slices() {
    let mut v = vec![(1, "a"), (2, "b"), (2, "c"), (3, "d"), (3, "e")];
    let (keep, rest) = dedup(&mut v);
    println!("{:?} {:?}", keep, rest);
    let mut w = [5u8, 6, 7];
    if let [first, .., last] = &mut w {
        std::mem::swap(first, last);
        *first += 10;
    }
    println!("{:?}", w);
    let mut one = [(9, 'x')];
    let (a, b) = dedup(&mut one);
    println!("{:?} {:?}", a, b);
}
fn main() {
    shapes();
    slices();
}
