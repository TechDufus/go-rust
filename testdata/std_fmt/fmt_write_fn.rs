// `std::fmt::write(&mut out, format_args!(..))` into a user fmt::Write and
// into a String (anstream's Adapter::write_fmt).
use std::fmt::{self, Write};

struct Upper(String);

impl Write for Upper {
    fn write_str(&mut self, s: &str) -> fmt::Result {
        self.0.push_str(&s.to_uppercase());
        Ok(())
    }
}

fn main() {
    let mut u = Upper(String::new());
    fmt::write(&mut u, format_args!("a{}c-{:>3}", 'b', 7)).unwrap();
    println!("{}", u.0);
    let mut s = String::new();
    std::fmt::write(&mut s, format_args!("{:?} {}", (1, "x"), 2.5)).unwrap();
    println!("{}", s);
}
