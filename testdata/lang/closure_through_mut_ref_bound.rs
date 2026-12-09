// A closure passed as `&mut |subtag| ..` to `f: &mut F` with
// `F: FnMut(&str) -> Result<(), E>`: its parameter is typed by the bound, with E
// left open or given by turbofish (icu_locale_core's for_each_subtag_str).
use std::fmt::Write;

struct Id {
    parts: Vec<&'static str>,
}

impl Id {
    fn for_each_subtag_str<E, F>(&self, f: &mut F) -> Result<(), E>
    where
        F: FnMut(&str) -> Result<(), E>,
    {
        for p in &self.parts {
            f(p)?;
        }
        Ok(())
    }

    fn write_to<W: Write + ?Sized>(&self, sink: &mut W) -> std::fmt::Result {
        let mut initial = true;
        self.for_each_subtag_str(&mut |subtag| {
            if initial {
                initial = false;
            } else {
                sink.write_char('-')?;
            }
            sink.write_str(subtag)
        })
    }

    fn len_hint(&self) -> usize {
        let mut result = 0;
        let mut initial = true;
        self.for_each_subtag_str::<std::convert::Infallible, _>(&mut |subtag| {
            if !initial {
                result += 1;
            }
            initial = false;
            result += subtag.len();
            Ok(())
        })
        .expect("infallible");
        result
    }
}

fn main() {
    let id = Id { parts: vec!["en", "Latn", "US"] };
    let mut s = String::new();
    id.write_to(&mut s).unwrap();
    println!("{} {}", s, id.len_hint());
}
