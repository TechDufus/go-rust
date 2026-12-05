use std::ops::{Deref, DerefMut};
use std::cell::Cell;

struct W { v: Vec<i32>, imm: Cell<u32>, mt: u32 }
impl Deref for W {
    type Target = Vec<i32>;
    fn deref(&self) -> &Vec<i32> { self.imm.set(self.imm.get() + 1); &self.v }
}
impl DerefMut for W {
    fn deref_mut(&mut self) -> &mut Vec<i32> { self.mt += 1; &mut self.v }
}

struct Counter(u32);
impl Counter {
    fn len(&mut self) -> u32 { self.0 += 1; self.0 }
}

fn main() {
    let mut w = W { v: vec![1, 2], imm: Cell::new(0), mt: 0 };
    let mut c = Counter(0);
    println!("{} {}", c.len(), w.len());
    println!("{} {}", (*w).len(), w.iter().count());
    w.push(3);
    println!("{} {}", w.imm.get(), w.mt);
}
