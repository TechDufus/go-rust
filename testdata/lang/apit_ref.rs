// Argument-position `&impl Trait` / `&mut impl Trait`: monomorphized per
// argument type (generic trait methods such as `write_to<W>` stay callable).
use std::fmt::{self, Write};

trait Writeable {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result;
    fn len_hint(&self) -> usize {
        0
    }
}

struct Name<'a>(&'a str);
impl Writeable for Name<'_> {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result {
        sink.write_str("<")?;
        sink.write_str(self.0)?;
        sink.write_char('>')
    }
    fn len_hint(&self) -> usize {
        self.0.len() + 2
    }
}

impl Writeable for u8 {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result {
        write!(sink, "{}", self)
    }
}

fn render(w: &impl Writeable) -> String {
    let mut s = String::with_capacity(w.len_hint());
    let _ = w.write_to(&mut s);
    s
}

fn twice(w: &mut impl Writeable, out: &mut String) {
    let _ = w.write_to(out);
    let _ = w.write_to(out);
}

fn main() {
    println!("{} {}", render(&Name("bob")), render(&42u8));
    let mut out = String::new();
    twice(&mut Name("x"), &mut out);
    println!("{}", out);
}
