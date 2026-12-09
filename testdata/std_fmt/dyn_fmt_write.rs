// fmt::Write through `&mut (impl Write + ?Sized)` (one instance per caller
// type) and through `&mut dyn Write` backed by a String or a Formatter:
// write_str, and the provided write_char / write_fmt.
use std::fmt::{self, Write};

fn write_hundreds(w: &mut (impl Write + ?Sized), n: u8) -> fmt::Result {
    if n >= 100 {
        return Err(fmt::Error);
    }
    w.write_char((b'0' + n / 10) as char)?;
    w.write_char((b'0' + n % 10) as char)
}

fn put(w: &mut dyn Write, c: char) -> fmt::Result {
    w.write_char(c)?;
    w.write_str("|")?;
    write!(w, "{}", 5)
}

struct Date(i32, u8);

impl fmt::Debug for Date {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write_hundreds(f, (self.0 / 100) as u8)?;
        write_hundreds(f, (self.0 % 100) as u8)?;
        f.write_char('-')?;
        write_hundreds(f, self.1)
    }
}

struct Viadyn;

impl fmt::Display for Viadyn {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        put(f, 'd')
    }
}

fn main() {
    println!("{:?}", Date(2024, 2));
    let mut s = String::new();
    write_hundreds(&mut s, 7).unwrap();
    put(&mut s, 'a').unwrap();
    println!("{} {}", s, Viadyn);
    println!("{}", write_hundreds(&mut s, 100).is_err());
}
