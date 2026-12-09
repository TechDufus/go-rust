// rev() over a user DoubleEndedIterator calls next_back (collect, for, a
// stored reversed iterator, last), and a struct literal with only a lifetime
// turbofish (`Wrap::<'a> { .. }`) still infers its type parameters.
struct Bytes<'a> {
    s: &'a [u8],
}

impl<'a> Iterator for Bytes<'a> {
    type Item = char;
    fn next(&mut self) -> Option<char> {
        let (&b, rest) = self.s.split_first()?;
        self.s = rest;
        Some(b as char)
    }
}

impl<'a> DoubleEndedIterator for Bytes<'a> {
    fn next_back(&mut self) -> Option<char> {
        let (&b, rest) = self.s.split_last()?;
        self.s = rest;
        Some((b as char).to_ascii_uppercase())
    }
}

fn rev_iters() {
    let r: String = Bytes { s: b"abc" }.rev().collect();
    println!("{}", r);
    let v: Vec<char> = Bytes { s: b"xyz" }.rev().map(|c| c).collect();
    println!("{:?}", v);
    for c in (Bytes { s: b"pq" }).rev() {
        print!("{}", c);
    }
    println!();
    let mut it = Bytes { s: b"mn" }.rev();
    println!("{:?} {:?} {:?}", it.next(), it.next(), it.next());
    println!("{:?}", Bytes { s: b"jk" }.rev().last());
}
struct Wrap<'a, H> {
    data: &'a [u8],
    handler: H,
}

impl<'a, H: Copy + std::fmt::Debug> Wrap<'a, H> {
    fn new(data: &'a [u8], handler: H) -> Self {
        Wrap::<'a> { data, handler }
    }
}

fn lifetime_args() {
    let w = Wrap::new(b"hi", 7u16);
    println!("{:?} {:?}", w.data, w.handler);
}
fn main() {
    rev_iters();
    lifetime_args();
}
