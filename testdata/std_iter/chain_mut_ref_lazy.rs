// `a.chain(&mut it)` with `it` a std iterator in a place pulls from it lazily:
// only the items the consumer takes leave `it` (itertools TupleWindows).
use std::iter::once;

fn take2<I: IntoIterator<Item = A>, A>(iter: I) -> Option<(A, A)> {
    let mut iter = iter.into_iter();
    Some((iter.next()?, iter.next()?))
}

struct Wins<'a> {
    iter: std::slice::Iter<'a, i32>,
    last: Option<(&'a i32, &'a i32)>,
}

impl<'a> Iterator for Wins<'a> {
    type Item = (&'a i32, &'a i32);
    fn next(&mut self) -> Option<Self::Item> {
        let new = self.iter.next()?;
        if let Some(ref mut last) = self.last {
            *last = (last.1, new);
            Some(*last)
        } else {
            let it = once(new).chain(&mut self.iter);
            self.last = take2(it);
            self.last
        }
    }
}

fn main() {
    let v = [3, 1, 4, 1, 5];
    let w = Wins { iter: v.iter(), last: None };
    println!("{:?}", w.map(|(a, b)| a + b).collect::<Vec<_>>());
    let mut r = 0..6;
    let firsts: Vec<i32> = [9].into_iter().chain(&mut r).take(3).collect();
    println!("{:?} {:?}", firsts, r);
    let mut o = vec![7, 8, 9].into_iter();
    let p: Vec<u8> = vec![1u8].into_iter().chain(&mut o).take(2).collect();
    println!("{:?} {:?}", p, o.next());
}
