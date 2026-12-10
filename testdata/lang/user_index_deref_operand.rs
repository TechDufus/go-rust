// A user `Index<StateID>` picked for a deref index operand (`remap[*next]`
// with `next: &mut StateID`, aho-corasick DFA remap), on Vec and slice.
use std::ops::{Index, IndexMut};

#[derive(Clone, Copy, Debug, PartialEq)]
struct StateID(u32);

impl<T> Index<StateID> for [T] {
    type Output = T;
    fn index(&self, i: StateID) -> &T {
        &self[i.0 as usize]
    }
}

impl<T> IndexMut<StateID> for [T] {
    fn index_mut(&mut self, i: StateID) -> &mut T {
        &mut self[i.0 as usize]
    }
}

impl<T> Index<StateID> for Vec<T> {
    type Output = T;
    fn index(&self, i: StateID) -> &T {
        &self[i.0 as usize]
    }
}

impl<T> IndexMut<StateID> for Vec<T> {
    fn index_mut(&mut self, i: StateID) -> &mut T {
        &mut self[i.0 as usize]
    }
}

fn main() {
    let remap = vec![StateID(2), StateID(0), StateID(1)];
    let mut trans = vec![StateID(0), StateID(1), StateID(2), StateID(1)];
    for next in trans[1..][..2].iter_mut() {
        *next = remap[*next];
    }
    println!("{:?}", trans);
    let r = &trans[3];
    let b = Box::new(StateID(1));
    println!("{:?} {:?}", remap[*r], remap[*b]);
    let mut counts = vec![0u8; 3];
    for s in trans.iter() {
        counts[*s] += 1;
    }
    println!("{:?}", counts);
}
