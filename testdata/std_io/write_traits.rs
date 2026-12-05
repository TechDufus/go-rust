use std::fmt::Write as FmtWrite;
use std::io::{self, BufWriter, Read, Write};

struct Upper<W: Write> {
    inner: W,
    written: usize,
}

impl<W: Write> Write for Upper<W> {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        let up: Vec<u8> = buf.iter().map(|b| if *b >= b'a' && *b <= b'z' { *b - 32 } else { *b }).collect();
        self.inner.write_all(&up)?;
        self.written += buf.len();
        Ok(buf.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        self.inner.flush()
    }
}

fn emit<W: Write>(w: &mut W, n: i32) -> io::Result<()> {
    for i in 0..n {
        writeln!(w, "item {} of {}", i + 1, n)?;
    }
    w.flush()
}

fn dyn_emit(w: &mut dyn Write) -> io::Result<()> {
    w.write_all(b"dyn ")?;
    write!(w, "{:>4}|{:<4}|{:^5}|\n", 1, 2, 3)
}

fn main() -> io::Result<()> {
    let mut v: Vec<u8> = Vec::new();
    writeln!(v, "hello {}", "vec")?;
    write!(&mut v, "{:03}", 7)?;
    v.write_all(b"!")?;
    println!("{:?}", v);
    println!("{}", v.len());

    let out = io::stdout();
    let mut w = BufWriter::new(out.lock());
    emit(&mut w, 3)?;
    dyn_emit(&mut w)?;
    drop(w);

    let mut up = Upper { inner: Vec::new(), written: 0 };
    write!(up, "mixed Case text {}", 42)?;
    println!("{:?} written={}", up.inner, up.written);

    let mut stdout = io::stdout();
    stdout.write_all(b"raw bytes\n")?;
    let n = stdout.write(b"partial\n")?;
    println!("wrote {}", n);
    let stderr = io::stderr();
    writeln!(stderr.lock(), "this goes to stderr")?;
    eprintln!("so does this");
    eprint!("and this");

    let mut s = "".to_string();
    write!(s, "{}+{}", 1, 2).unwrap();
    writeln!(s, "={}", 3).unwrap();
    s.write_str("tail").unwrap();
    s.write_char('!').unwrap();
    println!("{:?}", s);

    let mut bw = BufWriter::with_capacity(16, Vec::new());
    bw.write_all(b"abc")?;
    println!("buffered: {}", bw.buffer().len());
    let inner = bw.into_inner().unwrap();
    println!("{:?}", inner);

    let mut cur = io::Cursor::new(Vec::new());
    cur.write_all(b"cursor")?;
    println!("{:?} pos={}", cur.get_ref(), cur.position());
    println!("{:?}", cur.into_inner());

    let mut sink = io::sink();
    sink.write_all(b"ignored")?;
    let mut empty_buf = Vec::new();
    println!("{}", io::empty().read_to_end(&mut empty_buf)?);
    Ok(())
}
