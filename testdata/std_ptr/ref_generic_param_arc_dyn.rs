// A field `aut: &'a A` at A = Arc<dyn Aut> (aho-corasick's FindIter over
// Arc<dyn AcAutomaton>) borrows the Arc; dropping the iterator leaves it alive.
use std::sync::Arc;

trait Aut {
    fn kind(&self) -> u8;
}
struct D(u8);
impl Aut for D {
    fn kind(&self) -> u8 {
        self.0
    }
}
impl<A: Aut + ?Sized> Aut for Arc<A> {
    fn kind(&self) -> u8 {
        (**self).kind()
    }
}

struct Iter<'a, A> {
    aut: &'a A,
    n: u8,
}

impl<'a, A: Aut> Iter<'a, A> {
    fn new(aut: &'a A) -> Iter<'a, A> {
        Iter { aut, n: 0 }
    }
}

impl<'a, A: Aut> Iterator for Iter<'a, A> {
    type Item = u8;
    fn next(&mut self) -> Option<u8> {
        if self.n >= 2 {
            return None;
        }
        self.n += 1;
        Some(self.aut.kind() + self.n)
    }
}

struct Outer<'a>(Iter<'a, Arc<dyn Aut>>);

struct Ac {
    aut: Arc<dyn Aut>,
}

impl Ac {
    fn iter(&self) -> Outer<'_> {
        Outer(Iter::new(&self.aut))
    }
}

fn main() {
    let ac = Ac { aut: Arc::new(D(5)) };
    for _ in 0..3 {
        let v: Vec<u8> = ac.iter().0.collect();
        println!("{:?} {}", v, Arc::strong_count(&ac.aut));
    }
    println!("{}", ac.aut.kind());
}
