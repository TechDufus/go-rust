// E0308: `write!`/`writeln!` give a `Result<(), Error>` (also as the tail
// of a unit function, reported at the macro), and `T::from(x)` on a
// primitive T gives a T.
#![allow(unused)]
use std::fmt::{self, Write as _};
use std::io::Write;
fn a(mut w: Vec<u8>) { writeln!(w, "x") }
fn b(s: &mut String) { write!(s, "x") }
fn c() { let _: u32 = i32::from(0_u8); }
// fine
fn d(f: &mut fmt::Formatter) -> fmt::Result { writeln!(f, "x") }
fn e(mut w: Vec<u8>) -> std::io::Result<()> { writeln!(w, "x")?; write!(w, "y") }
fn g(s: &mut String) { write!(s, "x").unwrap(); let _ = writeln!(s); }
fn h() { let _: i64 = i64::from(3u8); let _: f64 = f64::from(1.5f32); }
fn main() {}
