// A generic struct built without type arguments (`B::new()`) has known
// fields before its parameters are inferred: `b.items.push(7u8)` pins T and
// a later call pins N (rustc accepts; no E0282).
use std::marker::PhantomData;

struct B<T, N> {
    items: Vec<T>,
    pos: usize,
    _n: PhantomData<N>,
}

impl<T, N> B<T, N> {
    fn new() -> Self {
        B { items: Vec::new(), pos: 0, _n: PhantomData }
    }
    fn done(self) -> (Vec<T>, PhantomData<N>) {
        (self.items, self._n)
    }
}

fn a() -> (Vec<u8>, PhantomData<u16>) {
    let mut b = B::new();
    b.pos += 1;
    b.done()
}

fn c() -> (Vec<u8>, PhantomData<u16>) {
    let mut b = B::new();
    b.items.push(7u8);
    b.done()
}

fn d() -> (Vec<u8>, PhantomData<u16>) {
    let mut b = B::new();
    [1u8].iter().for_each(|x| {
        b.items.push(*x);
        b.pos += 1;
    });
    b.done()
}

fn main() {
    println!("{:?} {:?} {:?}", a(), c(), d());
}
