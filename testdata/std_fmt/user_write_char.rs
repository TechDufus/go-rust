// fmt::Write provided methods on a user writer: write_char and write! go
// through its own write_str (writeable's WriteComparator).
use std::cmp::Ordering;
use std::fmt::{self, Write};

struct Cmp<'a> {
    code_units: &'a [u8],
    result: Ordering,
    log: Vec<String>,
}

impl fmt::Write for Cmp<'_> {
    fn write_str(&mut self, other: &str) -> fmt::Result {
        self.log.push(other.to_string());
        if self.result != Ordering::Equal {
            return Ok(());
        }
        let (this, remainder) = self.code_units.split_at_checked(other.len()).unwrap_or((self.code_units, &[]));
        self.code_units = remainder;
        self.result = this.cmp(other.as_bytes());
        Ok(())
    }
}

fn emit<W: fmt::Write + ?Sized>(n: u32, s: &str, sink: &mut W) -> fmt::Result {
    write!(sink, "{}", n)?;
    sink.write_char(':')?;
    sink.write_str(s)
}

fn main() {
    let mut c = Cmp { code_units: b"1234:abc", result: Ordering::Equal, log: vec![] };
    emit(1234, "abc", &mut c).unwrap();
    println!("{:?} {:?} {:?}", c.result, c.code_units, c.log);
    let a: &[u8] = b"ab";
    println!("{:?} {:?}", a.cmp(b"ab".as_slice()), a.split_at_checked(5));
}
