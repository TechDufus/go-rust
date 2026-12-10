// A user `impl Index<Span> for [u8]` / `for str` (regex-automata's haystack[span]),
// IndexMut through as_mut_slice(), and indexing by std range values (`let r =
// 1..3; &v[r]`, inclusive, from, to) rather than range literals.
use std::ops::{Index, IndexMut, Range};

#[derive(Clone, Copy, Debug)]
struct Span {
    start: usize,
    end: usize,
}

impl Span {
    fn range(&self) -> Range<usize> {
        self.start..self.end
    }
}

impl Index<Span> for [u8] {
    type Output = [u8];
    fn index(&self, index: Span) -> &[u8] {
        &self[index.range()]
    }
}

impl IndexMut<Span> for [u8] {
    fn index_mut(&mut self, index: Span) -> &mut [u8] {
        &mut self[index.range()]
    }
}

impl Index<Span> for str {
    type Output = str;
    fn index(&self, index: Span) -> &str {
        &self[index.range()]
    }
}

fn prefix(haystack: &[u8], span: Span, needle: &[u8]) -> Option<Span> {
    if haystack[span].starts_with(needle) {
        Some(Span { end: span.start + needle.len(), ..span })
    } else {
        None
    }
}

fn main() {
    let h = b"hello world";
    let sp = Span { start: 6, end: 11 };
    println!("{:?}", &h[sp]);
    println!("{:?}", prefix(h, sp, b"wor"));
    println!("{:?}", prefix(h, sp, b"xyz"));
    let mut v = vec![1u8, 2, 3, 4, 5];
    v.as_mut_slice()[Span { start: 1, end: 3 }].reverse();
    println!("{:?} {}", v, v[..][Span { start: 0, end: 2 }].len());
    let s = "abcdef";
    println!("{}", &s[Span { start: 2, end: 4 }]);
    let r = 1..3;
    let ri = 2..=4;
    let arr = [9u8, 8, 7, 6, 5];
    println!("{:?} {:?} {} {:?}", &v[r.clone()], &arr[ri.clone()], &s[r], &arr[..][3..]);
    let rf = 3..;
    let rt = ..2;
    println!("{:?} {:?} {}", &v[rf], &arr[rt], &s[ri]);
}
