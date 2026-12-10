// A trait method with `where Self: Sized` (returning a type generic over Self,
// aho-corasick's try_find_iter) is callable on concrete types and left out of
// the trait object, which still dispatches the other methods.
struct FindIter<'a, A> {
    aut: &'a A,
    at: usize,
}

impl<'a, A: Automaton> Iterator for FindIter<'a, A> {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        let r = self.aut.step(self.at);
        self.at += 1;
        r
    }
}

trait Automaton {
    fn step(&self, at: usize) -> Option<usize>;
    fn name(&self) -> String {
        "aut".to_string()
    }
    fn find_iter<'a>(&'a self) -> FindIter<'a, Self>
    where
        Self: Sized,
    {
        FindIter { aut: self, at: 0 }
    }
}

struct Upto(usize);

impl Automaton for Upto {
    fn step(&self, at: usize) -> Option<usize> {
        if at < self.0 {
            Some(at * 3)
        } else {
            None
        }
    }
}

fn main() {
    let u = Upto(4);
    let v: Vec<usize> = u.find_iter().collect();
    println!("{:?}", v);
    let d: &dyn Automaton = &Upto(2);
    println!("{} {:?} {:?}", d.name(), d.step(1), d.step(5));
    let b: Box<dyn Automaton> = Box::new(Upto(1));
    println!("{:?}", b.step(0));
}
