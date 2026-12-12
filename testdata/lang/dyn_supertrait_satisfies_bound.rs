// `impl<A: Automaton> Iterator for FindIter<A>` used at A = Arc<dyn AcAutomaton>
// where `AcAutomaton: Automaton` (aho-corasick): a trait object satisfies
// bounds on its trait's supertraits.
use std::sync::Arc;

trait Automaton {
    fn step(&self, i: usize) -> Option<usize>;
}

trait AcAutomaton: Automaton + Send + Sync {}

impl<A: Automaton + ?Sized> Automaton for Arc<A> {
    fn step(&self, i: usize) -> Option<usize> {
        (**self).step(i)
    }
}

struct Evens(usize);
impl Automaton for Evens {
    fn step(&self, i: usize) -> Option<usize> {
        if i < self.0 { Some(i * 2) } else { None }
    }
}
impl AcAutomaton for Evens {}

struct FindIter<'a, A> {
    aut: &'a A,
    i: usize,
}

impl<'a, A: Automaton> Iterator for FindIter<'a, A> {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        let r = self.aut.step(self.i)?;
        self.i += 1;
        Some(r)
    }
}

struct Outer<'a>(FindIter<'a, Arc<dyn AcAutomaton>>);

impl<'a> Iterator for Outer<'a> {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        self.0.next()
    }
}

fn main() {
    let a: Arc<dyn AcAutomaton> = Arc::new(Evens(4));
    let it = Outer(FindIter { aut: &a, i: 0 });
    println!("{:?}", it.collect::<Vec<_>>());
}
