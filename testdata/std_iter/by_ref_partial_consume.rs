// `it.by_ref().take(n)` (and filter/take, for-break, for_each, String::extend)
// over a slice, vec or range iterator held in a place pulls lazily: the items
// it did not take stay in `it` (itertools LazyBuffer::prefill).
struct Lazy<I: Iterator> {
    it: I,
    buffer: Vec<I::Item>,
}

impl<I: Iterator> Lazy<I> {
    fn prefill(&mut self, len: usize) {
        let delta = len.saturating_sub(self.buffer.len());
        if delta > 0 {
            self.buffer.extend(self.it.by_ref().take(delta));
        }
    }
    fn get_next(&mut self) -> bool {
        if let Some(x) = self.it.next() {
            self.buffer.push(x);
            true
        } else {
            false
        }
    }
}

fn main() {
    let mut l = Lazy { it: 1..=6, buffer: Vec::new() };
    l.prefill(2);
    println!("{:?}", l.buffer);
    l.get_next();
    l.prefill(5);
    println!("{:?} {:?}", l.buffer, l.it.next());
    let v = vec![10, 20, 30, 40];
    let mut it = v.iter();
    let first: Vec<_> = it.by_ref().take(2).collect();
    println!("{:?} {:?}", first, it.collect::<Vec<_>>());
    let mut o = vec!['a', 'b', 'c'].into_iter();
    let mut got = String::new();
    got.extend(o.by_ref().take(1));
    println!("{} {:?}", got, o.next());
    let nums = [1, 2, 3, 4, 5, 6, 7];
    let mut ni = nums.iter();
    let evens: Vec<_> = ni.by_ref().filter(|x| **x % 2 == 0).take(2).collect();
    println!("{:?} {:?}", evens, ni.next());
    let mut r = 0..10;
    for x in r.by_ref() {
        if x == 3 {
            break;
        }
    }
    println!("{:?}", r);
    let mut w = vec![1, 2, 3, 4].into_iter();
    w.by_ref().take(3).for_each(|x| print!("{} ", x));
    println!("{:?}", w.next());
}
