// `Writeable::write_to(&self, f)` with `fn write_to<W: fmt::Write + ?Sized>(&self,
// sink: &mut W)` called from Display::fmt: W is the Formatter (icu_locale_core's
// impl_display_with_writeable!), and a String sink through the same UFCS path.
use std::fmt;

trait Writeable {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result;
}

struct Loc(&'static str, u8);

impl Writeable for Loc {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result {
        sink.write_str(self.0)?;
        write!(sink, "-{}", self.1)
    }
}

macro_rules! impl_display_with_writeable {
    ($type:ty) => {
        impl fmt::Display for $type {
            fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
                Writeable::write_to(&self, f)
            }
        }
    };
}

impl<T: Writeable + ?Sized> Writeable for &T {
    fn write_to<W: fmt::Write + ?Sized>(&self, sink: &mut W) -> fmt::Result {
        (*self).write_to(sink)
    }
}

impl_display_with_writeable!(Loc);

fn main() {
    let l = Loc("en", 7);
    println!("{} [{:>8}]", l, l.to_string());
    let mut s = String::new();
    Writeable::write_to(&l, &mut s).unwrap();
    println!("{}", s);
}
