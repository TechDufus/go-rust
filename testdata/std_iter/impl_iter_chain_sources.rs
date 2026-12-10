// Adapter chains and terminals rooted at a fn returning `impl Iterator`
// (regex-syntax ascii_class): map + collect into Vec / BTreeSet / HashSet /
// String, and map + sum.
use std::collections::{BTreeSet, HashSet};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord)]
struct R {
    s: u8,
    e: u8,
}

impl R {
    fn new(s: u8, e: u8) -> R {
        R { s, e }
    }
}

enum Kind {
    Alnum,
    Digit,
}

fn ascii_class(kind: &Kind) -> impl Iterator<Item = (u8, u8)> {
    let slice: &'static [(u8, u8)] = match *kind {
        Kind::Alnum => &[(b'0', b'9'), (b'A', b'Z'), (b'a', b'z')],
        Kind::Digit => &[(b'0', b'9')],
    };
    slice.iter().copied()
}

fn as_chars(kind: &Kind) -> impl Iterator<Item = (char, char)> {
    ascii_class(kind).map(|(s, e)| (char::from(s), char::from(e)))
}

fn main() {
    let ranges: Vec<_> = ascii_class(&Kind::Alnum).map(|(s, e)| R::new(s, e)).collect();
    println!("{:?}", ranges);
    let cs: Vec<(char, char)> = as_chars(&Kind::Digit).collect();
    println!("{:?}", cs);
    let set: BTreeSet<u8> = ascii_class(&Kind::Alnum).map(|(s, _)| s).collect();
    println!("{:?}", set);
    let n: usize = ascii_class(&Kind::Alnum).map(|(s, e)| (e - s) as usize + 1).sum();
    let hs: HashSet<R> = ascii_class(&Kind::Digit).map(|(s, e)| R::new(s, e)).collect();
    println!("{} {}", n, hs.len());
    let s: String = as_chars(&Kind::Alnum).map(|(a, _)| a).collect();
    println!("{}", s);
}
