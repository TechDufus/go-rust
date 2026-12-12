// An untyped `Vec::new()` local passed as `&mut out` for a parameter bounded
// by io::Write (aho-corasick try_stream_replace_all): it is a Vec<u8>, also
// inside the closure that writes through `&mut W`.
use std::io::Write;

struct Ac;

impl Ac {
    fn replace_all<W: Write>(&self, wtr: W, reps: &[&str]) -> std::io::Result<()> {
        self.replace_with(wtr, |i, w| w.write_all(reps[i].as_bytes()))
    }
    fn replace_with<W: Write, F: FnMut(usize, &mut W) -> std::io::Result<()>>(&self, mut wtr: W, mut f: F) -> std::io::Result<()> {
        wtr.write_all(b"<")?;
        for i in 0..2 {
            f(i, &mut wtr)?;
        }
        wtr.write_all(b">")
    }
}

fn main() {
    let ac = Ac;
    let mut out = Vec::new();
    ac.replace_all(&mut out, &["a", "b"]).unwrap();
    println!("{:?}", String::from_utf8(out).unwrap());
}
