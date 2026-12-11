// `-> impl Iterator<Item = u32>` returning `if c { E::A(filter) } else { E::B(0..4) }`:
// one concrete E<Filter, Range<u32>> inferred across both arms (each arm fixes
// one parameter) and the opaque Item reaching the default integer literals.
enum E<L, R> {
    A(L),
    B(R),
}

impl<L: Iterator, R: Iterator<Item = L::Item>> Iterator for E<L, R> {
    type Item = L::Item;
    fn next(&mut self) -> Option<Self::Item> {
        match self {
            E::A(inner) => inner.next(),
            E::B(inner) => inner.next(),
        }
    }
}

fn evens_or_all(even: bool) -> impl Iterator<Item = u32> {
    if even {
        E::A((0..10).filter(|x| x % 2 == 0))
    } else {
        E::B(0..4)
    }
}

fn main() {
    println!("{:?}", evens_or_all(true).collect::<Vec<_>>());
    println!("{:?}", evens_or_all(false).collect::<Vec<_>>());
    let v = vec![7u8, 8];
    let mut it: E<std::vec::IntoIter<u8>, std::iter::Copied<std::slice::Iter<'_, u8>>> = E::A(v.clone().into_iter());
    println!("{:?} {:?}", it.next(), it.next());
    let mut it2: E<std::vec::IntoIter<u8>, std::iter::Copied<std::slice::Iter<'_, u8>>> = E::B(v.iter().copied());
    println!("{:?}", it2.next());
}
