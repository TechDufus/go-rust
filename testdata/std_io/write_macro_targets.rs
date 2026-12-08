// `write!` / `writeln!` append to their target (String, Vec<u8>, user
// fmt::Write and io::Write implementations) instead of printing.
use std::fmt;
use std::fmt::Write as FmtWrite;
use std::io;
use std::io::Write;

struct Upper(String);
impl fmt::Write for Upper {
    fn write_str(&mut self, s: &str) -> fmt::Result {
        self.0.push_str(&s.to_uppercase());
        Ok(())
    }
}

struct Counting {
    bytes: usize,
    data: Vec<u8>,
}
impl io::Write for Counting {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        self.bytes += buf.len();
        self.data.extend_from_slice(buf);
        Ok(buf.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn render(out: &mut String, items: &[i32]) -> fmt::Result {
    for (i, x) in items.iter().enumerate() {
        if i > 0 {
            write!(out, ", ")?;
        }
        write!(out, "{:>3}", x)?;
    }
    writeln!(out)
}

fn main() {
    let mut s = String::new();
    write!(s, "{}-{}", 1, "a").unwrap();
    writeln!(s, "!").unwrap();
    println!("[{}]", s);
    let mut v: Vec<u8> = Vec::new();
    write!(v, "x{}", 2).unwrap();
    writeln!(&mut v, "y").unwrap();
    println!("{:?}", v);
    let mut u = Upper(String::new());
    write!(u, "hello {}", "world").unwrap();
    println!("{}", u.0);
    let mut c = Counting { bytes: 0, data: Vec::new() };
    writeln!(c, "n={}", 42).unwrap();
    println!("{} {:?}", c.bytes, String::from_utf8(c.data));
    let mut table = String::new();
    render(&mut table, &[1, 22, 333]).unwrap();
    print!("{}", table);
    s.write_str("tail").unwrap();
    s.write_char('.').unwrap();
    println!("{}", s);
}
