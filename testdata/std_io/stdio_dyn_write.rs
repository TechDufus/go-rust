// io::stdout() / io::stderr() (also fully qualified and locked) as writers,
// directly and as `&mut dyn io::Write` / `Box<dyn Write>`, beside Vec<u8> and a
// user type implementing only write + flush: write_all loops over short
// writes, write! goes through write_all.
use std::io::{self, Write};

struct Counter {
    n: usize,
    log: Vec<u8>,
}

impl Write for Counter {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        // Accept at most 3 bytes per call, as a short-writing sink.
        let k = buf.len().min(3);
        self.n += 1;
        self.log.extend_from_slice(&buf[..k]);
        Ok(k)
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn emit(w: &mut dyn Write, tag: &str) -> io::Result<()> {
    w.write_all(tag.as_bytes())?;
    write!(w, "[{}]", tag.len())?;
    let k = w.write(b"xy")?;
    writeln!(w, " k={}", k)?;
    w.flush()
}

fn main() {
    let mut v: Vec<u8> = Vec::new();
    emit(&mut v, "vec").unwrap();
    print!("{}", String::from_utf8(v).unwrap());

    let mut c = Counter { n: 0, log: Vec::new() };
    emit(&mut c, "counter").unwrap();
    println!("{} calls: {}", c.n > 0, String::from_utf8_lossy(&c.log).trim_end());

    emit(&mut io::stdout(), "stdout").unwrap();
    emit(&mut io::stderr(), "stderr").unwrap();
    let mut boxed: Box<dyn Write> = Box::new(io::stdout().lock());
    emit(&mut boxed, "boxed").unwrap();
    let out = io::stdout();
    let mut l = out.lock();
    writeln!(l, "lock {}", 1).unwrap();
    let n = io::stdout().write(b"raw\n").unwrap();
    println!("{}", n);
    std::io::stdout().write_all(b"full\n").unwrap();
}
