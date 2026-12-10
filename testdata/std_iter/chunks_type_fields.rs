// Struct fields typed `iter::Enumerate<slice::Chunks<T>>` / `slice::Windows<T>`
// (regex-automata dense StateIter) and Vec::dedup of struct elements.
use std::iter;
use std::slice;

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct StateID(u32);

struct Table {
    table: Vec<StateID>,
    stride: usize,
}

struct StateIter<'a> {
    it: iter::Enumerate<slice::Chunks<'a, StateID>>,
}

impl<'a> Iterator for StateIter<'a> {
    type Item = (usize, &'a [StateID]);
    fn next(&mut self) -> Option<Self::Item> {
        self.it.next()
    }
}

struct Pairs<'a> {
    w: slice::Windows<'a, u8>,
}

impl Table {
    fn states(&self) -> StateIter<'_> {
        StateIter { it: self.table.chunks(self.stride).enumerate() }
    }
}

fn main() {
    let t = Table { table: (0..7).map(StateID).collect(), stride: 3 };
    for (i, s) in t.states() {
        println!("{} {:?}", i, s);
    }
    let v = [1u8, 2, 3];
    let mut p = Pairs { w: v.windows(2) };
    println!("{:?} {:?} {:?}", p.w.next(), p.w.next(), p.w.next());
    let mut ids = vec![StateID(3), StateID(3), StateID(1), StateID(1), StateID(3)];
    ids.dedup();
    println!("{:?}", ids);
}
