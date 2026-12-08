use writeable::{LengthHint, Writeable};
use std::fmt;

struct Pair(u32, &'static str);
impl Writeable for Pair {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result {
        self.0.write_to(sink)?;
        sink.write_char(':')?;
        sink.write_str(self.1)
    }
    fn writeable_length_hint(&self) -> LengthHint {
        self.0.writeable_length_hint() + 1 + self.1.len()
    }
}

fn main() {
    let p = Pair(1234, "abc");
    println!("{}", p.write_to_string());
    println!("{:?}", p.writeable_length_hint());
    println!("{} {}", (-42i64).write_to_string(), "x".write_to_string());
    println!("{:?}", writeable::cmp_utf8(&p, b"1234:abc"));
}
