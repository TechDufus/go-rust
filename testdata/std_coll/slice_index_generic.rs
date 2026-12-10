// A container indexing through `impl<I: SliceIndex<[T]>> Index<I>` (smallvec's
// shape): an integer literal index is a usize, `I::Output` is T for it and the
// slice for a range, and `**self` derefs through the user Deref.
use std::ops::{Deref, DerefMut, Index, IndexMut};
use std::slice::SliceIndex;

trait Array {
    type Item;
}
impl<T, const N: usize> Array for [T; N] {
    type Item = T;
}
struct Sv<A: Array> {
    data: Vec<A::Item>,
}
impl<A: Array> Deref for Sv<A> {
    type Target = [A::Item];
    fn deref(&self) -> &[A::Item] {
        &self.data
    }
}
impl<A: Array> DerefMut for Sv<A> {
    fn deref_mut(&mut self) -> &mut [A::Item] {
        &mut self.data
    }
}
impl<A: Array, I: SliceIndex<[A::Item]>> Index<I> for Sv<A> {
    type Output = I::Output;
    fn index(&self, index: I) -> &I::Output {
        &(**self)[index]
    }
}
impl<A: Array, I: SliceIndex<[A::Item]>> IndexMut<I> for Sv<A> {
    fn index_mut(&mut self, index: I) -> &mut I::Output {
        &mut (&mut **self)[index]
    }
}
fn main() {
    let mut s: Sv<[char; 4]> = Sv { data: vec!['a', 'b', 'c'] };
    s[1] = 'z';
    let c = s[2];
    println!("{} {} {:?}", s[1], c, &s[..2]);
}
