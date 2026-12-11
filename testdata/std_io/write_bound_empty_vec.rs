// `Strip::new(Vec::new())` where the impl bounds `S: Write`: the empty
// Vec is a Vec<u8>, the only Vec that is a writer (anstream StripStream).
use std::io::Write;

struct Strip<S> {
    raw: S,
    n: usize,
}

impl<S> Strip<S>
where
    S: Write,
{
    fn new(raw: S) -> Self {
        Strip { raw, n: 0 }
    }
    fn into_inner(self) -> S {
        self.raw
    }
}

impl<S: Write> Write for Strip<S> {
    fn write(&mut self, buf: &[u8]) -> std::io::Result<usize> {
        let kept: Vec<u8> = buf.iter().copied().filter(|b| *b != b'#').collect();
        self.n += kept.len();
        self.raw.write_all(&kept)?;
        Ok(buf.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        self.raw.flush()
    }
}

fn main() {
    let mut s = Strip::new(Vec::new());
    s.write_all(b"a#b#c").unwrap();
    write!(s, "-{}#", 42).unwrap();
    s.flush().unwrap();
    let n = s.n;
    println!("{} {:?}", n, String::from_utf8(s.into_inner()).unwrap());
}
