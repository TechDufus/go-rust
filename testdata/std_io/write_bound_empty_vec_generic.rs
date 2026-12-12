// An untyped `Vec::new()` passed for a parameter bounded by io::Write is a
// Vec<u8> (the only Vec implementing Write): a user generic fn, a method of a
// user impl bounded by Write, and std's BufWriter.
use std::io::{BufWriter, Write};

fn fill<W: Write>(mut w: W) -> W {
    w.write_all(b"hi").unwrap();
    w
}

struct Sink<W> {
    w: W,
}

impl<W: Write> Sink<W> {
    fn new(w: W) -> Self {
        Sink { w }
    }
    fn put(&mut self, s: &str) {
        self.w.write_all(s.as_bytes()).unwrap();
    }
}

fn main() {
    let v = fill(Vec::new());
    println!("{:?}", v);
    let mut s = Sink::new(Vec::new());
    s.put("ab");
    println!("{:?}", s.w);
    let mut b = BufWriter::new(Vec::new());
    b.write_all(b"xyz").unwrap();
    println!("{:?}", b.into_inner().unwrap());
}
