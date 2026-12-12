// `str::len(self)` inside `impl Len for &str` is str's inherent len, not the
// impl's own method (an impl for `&str` is `<&str>::len`); `s.len()` on a
// `&str` is inherent too.
trait Len {
    fn len(&self) -> usize;
}
impl<'a> Len for &'a str {
    fn len(&self) -> usize {
        str::len(self) + 100
    }
}

fn main() {
    let s: &str = "abc";
    println!("{} {}", Len::len(&s), s.len());
}
