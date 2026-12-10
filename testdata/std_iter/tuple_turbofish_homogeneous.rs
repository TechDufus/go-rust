// `tuple_windows::<(_, _)>()` (itertools): T is a tuple of the receiver's Item,
// from `Self: Iterator<Item = T::Item>` with `T: HomogeneousTuple`.
pub trait HomogeneousTuple {
    type Item;
    fn from_slice(v: &[Self::Item]) -> Self;
    fn arity() -> usize;
}

impl<A: Clone> HomogeneousTuple for (A, A) {
    type Item = A;
    fn from_slice(v: &[A]) -> Self {
        (v[0].clone(), v[1].clone())
    }
    fn arity() -> usize {
        2
    }
}

impl<A: Clone> HomogeneousTuple for (A, A, A) {
    type Item = A;
    fn from_slice(v: &[A]) -> Self {
        (v[0].clone(), v[1].clone(), v[2].clone())
    }
    fn arity() -> usize {
        3
    }
}

pub struct TupleWindows<I: Iterator, T> {
    buf: Vec<I::Item>,
    it: I,
    _t: std::marker::PhantomData<T>,
}

impl<I, T> Iterator for TupleWindows<I, T>
where
    I: Iterator<Item = T::Item>,
    T: HomogeneousTuple,
    T::Item: Clone,
{
    type Item = T;
    fn next(&mut self) -> Option<T> {
        while self.buf.len() < T::arity() {
            self.buf.push(self.it.next()?);
        }
        let out = T::from_slice(&self.buf);
        self.buf.remove(0);
        Some(out)
    }
}

pub trait Tools: Iterator {
    fn tuple_windows<T>(self) -> TupleWindows<Self, T>
    where
        Self: Sized + Iterator<Item = T::Item>,
        T: HomogeneousTuple,
        T::Item: Clone,
    {
        TupleWindows { buf: Vec::new(), it: self, _t: std::marker::PhantomData }
    }
}

impl<I: Iterator> Tools for I {}

fn main() {
    let v = vec![3, 1, 4, 1, 5];
    let s: Vec<i32> = v.iter().tuple_windows::<(_, _)>().map(|(a, b)| a + b).collect();
    println!("{:?}", s);
    let t: Vec<(char, char, char)> = "abcd".chars().tuple_windows::<(_, _, _)>().collect();
    println!("{:?}", t);
}
