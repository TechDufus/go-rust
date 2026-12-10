// A user `impl IndexMut<PatternID> for [T]` through a `Box<[T]>` field / local
// (regex-automata PatternSet::insert): the receiver is `&mut [T]`.
use std::ops::{Index, IndexMut};

#[derive(Clone, Copy, Debug)]
struct PatternID(u32);

impl<T> Index<PatternID> for [T] {
    type Output = T;
    fn index(&self, i: PatternID) -> &T {
        &self[i.0 as usize]
    }
}

impl<T> IndexMut<PatternID> for [T] {
    fn index_mut(&mut self, i: PatternID) -> &mut T {
        &mut self[i.0 as usize]
    }
}

struct PatternSet {
    len: usize,
    which: Box<[bool]>,
}

impl PatternSet {
    fn insert(&mut self, pid: PatternID) -> bool {
        if self.which[pid] {
            return false;
        }
        self.len += 1;
        self.which[pid] = true;
        true
    }
}

fn main() {
    let mut s = PatternSet { len: 0, which: vec![false; 4].into_boxed_slice() };
    println!("{} {} {}", s.insert(PatternID(2)), s.insert(PatternID(2)), s.insert(PatternID(0)));
    println!("{} {:?}", s.len, s.which);
    let mut b: Box<[u8]> = Box::new([1, 2, 3]);
    b[PatternID(1)] += 10;
    println!("{:?} {}", b, b[PatternID(2)]);
}
