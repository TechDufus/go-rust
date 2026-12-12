// Several user `impl Index<Idx> for [T]` (aho-corasick: PatternID, SmallIndex):
// indexing picks the impl by the index type, also for Vec and IndexMut.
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

impl<T> Index<PatternID> for Vec<T> {
    type Output = T;
    fn index(&self, i: PatternID) -> &T {
        &self[i.0 as usize]
    }
}

#[derive(Clone, Copy, Debug)]
struct SmallIndex(u32);

impl<T> Index<SmallIndex> for [T] {
    type Output = T;
    fn index(&self, i: SmallIndex) -> &T {
        &self[i.0 as usize + 1]
    }
}

fn pick<B: AsRef<[u8]>>(reps: &[B], p: PatternID) -> &[u8] {
    reps[p].as_ref()
}

fn with<F: FnMut(PatternID) -> usize>(mut f: F) -> usize {
    f(PatternID(1)) + f(PatternID(2))
}

fn lens<B: AsRef<[u8]>>(reps: &[B]) -> usize {
    with(|p| reps[p].as_ref().len())
}

fn main() {
    let reps = ["one", "two", "three"];
    println!("{:?}", pick(&reps, PatternID(1)));
    let mut v = vec![10, 20, 30];
    v.as_mut_slice()[PatternID(2)] += 5;
    println!("{} {:?}", v[PatternID(0)], v);
    println!("{}", lens(&reps));
    let s: &[&str] = &reps;
    println!("{}", s[PatternID(2)]);
    println!("{}", s[SmallIndex(0)]);
}
