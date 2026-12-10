// `vec![]` passed for `J: IntoIterator<Item = R>` is a Vec<R> (regex-syntax
// ClassUnicode::empty).
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct R(u32, u32);

#[derive(Debug)]
struct Set<I> {
    ranges: Vec<I>,
    folded: bool,
}

impl<I: Ord + Copy> Set<I> {
    fn new<T: IntoIterator<Item = I>>(items: T) -> Set<I> {
        let mut ranges: Vec<I> = items.into_iter().collect();
        ranges.sort();
        let folded = ranges.is_empty();
        Set { ranges, folded }
    }
}

#[derive(Debug)]
struct Class {
    set: Set<R>,
}

impl Class {
    fn new<J>(ranges: J) -> Class
    where
        J: IntoIterator<Item = R>,
    {
        Class { set: Set::new(ranges) }
    }
    fn empty() -> Class {
        Class::new(vec![])
    }
}

fn main() {
    println!("{:?}", Class::empty());
    println!("{:?}", Class::new(vec![R(5, 6), R(1, 2)]));
    let s: Set<u8> = Set::new(vec![]);
    println!("{:?}", s);
}
