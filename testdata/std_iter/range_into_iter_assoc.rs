// `J::IntoIter` of a range or other iterator is the iterator itself
// (itertools `cartesian_product`): ranges keep their Debug form through
// `into_iter()`, and char ranges step natively, skipping the surrogate gap.
#[derive(Clone, Debug)]
struct Product<I, J> {
    a: I,
    b: J,
}

trait Tools: Iterator {
    fn prod<J>(self, other: J) -> Product<Self, J::IntoIter>
    where
        Self: Sized,
        J: IntoIterator,
        J::IntoIter: Clone,
    {
        Product { a: self, b: other.into_iter() }
    }
}

impl<I: Iterator> Tools for I {}

fn f<J: IntoIterator>(j: J) -> J::IntoIter {
    j.into_iter()
}

fn main() {
    let p = (1..4).prod('a'..'c');
    println!("{:?}", p);
    let mut b = p.b.clone();
    println!("{:?} {:?}", b.next(), p.a.count());
    let q = (0..2).prod(vec![7u8, 8]);
    println!("{:?}", q.b.collect::<Vec<_>>());
    let r = 'a'..'c';
    println!("{:?}", r.clone().into_iter());
    println!("{:?} {:?}", f('a'..'c'), f(1..3));
    let mut gap = '\u{D7FE}'..='\u{E001}';
    let mut seen = Vec::new();
    while let Some(c) = gap.next() {
        seen.push(c as u32);
    }
    println!("{:x?}", seen);
    let mut back = '\u{D7FF}'..'\u{E002}';
    println!("{:x?} {:x?} {:x?}", back.next_back().map(|c| c as u32), back.next_back().map(|c| c as u32), back.next_back().map(|c| c as u32));
}
