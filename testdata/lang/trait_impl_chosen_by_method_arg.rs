// Two impls of one generic trait for the same self type (winnow's `Offset for
// &str` / `Offset<Checkpoint<&str>> for &str`, `Compare<char>` / `Compare<&[u8]>`
// for `&[u8]`): the method call's argument types pick the impl.
#[derive(Clone, Copy, Debug)]
struct Checkpoint<T>(T);

trait Offset<Start = Self> {
    fn offset_from(&self, start: &Start) -> usize;
}

impl<'a> Offset for &'a str {
    fn offset_from(&self, start: &Self) -> usize {
        start.len() - self.len()
    }
}

impl<'a> Offset<Checkpoint<&'a str>> for &'a str {
    fn offset_from(&self, start: &Checkpoint<&'a str>) -> usize {
        100 + start.0.len() - self.len()
    }
}

#[derive(Debug)]
enum Cmp {
    Ok(usize),
    No,
}

trait Compare<T> {
    fn compare(&self, t: T) -> Cmp;
}

impl<'b> Compare<&'b [u8]> for &[u8] {
    fn compare(&self, t: &'b [u8]) -> Cmp {
        if self.starts_with(t) { Cmp::Ok(t.len()) } else { Cmp::No }
    }
}

impl Compare<char> for &[u8] {
    fn compare(&self, t: char) -> Cmp {
        let mut b = [0; 4];
        let s: &[u8] = t.encode_utf8(&mut b).as_bytes();
        self.compare(s)
    }
}

impl Compare<char> for &str {
    fn compare(&self, t: char) -> Cmp {
        self.as_bytes().compare(t)
    }
}

fn start<'a>(s: &&'a str) -> Checkpoint<&'a str> {
    Checkpoint(*s)
}

fn main() {
    let full = "hello";
    let cur = &full[2..];
    let cp = start(&full);
    println!("{} {}", cur.offset_from(&full), cur.offset_from(&cp));
    println!("{:?} {:?}", "xyz".compare('x'), "xyz".compare('y'));
}
