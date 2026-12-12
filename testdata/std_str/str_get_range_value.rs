// str::get with a Range / RangeInclusive value (not a range literal), as
// toml_edit's RawString does with `input.get(span.clone())`.
use std::ops::Range;

fn part<'a>(s: &'a str, span: &Range<usize>) -> &'a str {
    s.get(span.clone()).unwrap_or("?")
}

fn main() {
    let s = "hello world";
    println!("{} {}", part(s, &(0..5)), part(s, &(6..11)));
    println!("{:?} {:?}", s.get(3..2), s.get(4..=6));
    let r = 2..40;
    println!("{:?}", s.get(r));
    let owned = String::from("abcdef");
    let ri = 1..=3;
    println!("{:?}", owned.get(ri));
}
