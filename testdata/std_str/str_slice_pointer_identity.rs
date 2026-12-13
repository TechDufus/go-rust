// Substrings (`&t[i..]`, `t.get(..)`, `chars.as_str()` after next/next_back)
// point into their source: icu_normalizer's pass-through sink compares
// `s.as_ptr()` with the input's to find the normalized prefix.
use core::fmt::Write;

struct Sink<'a> {
    expect: &'a str,
}

impl Write for Sink<'_> {
    fn write_str(&mut self, s: &str) -> core::fmt::Result {
        if core::ptr::eq(s.as_ptr(), self.expect.as_ptr()) {
            self.expect = &self.expect[s.len()..];
            Ok(())
        } else {
            Err(core::fmt::Error {})
        }
    }

    fn write_char(&mut self, c: char) -> core::fmt::Result {
        let mut iter = self.expect.chars();
        if iter.next() == Some(c) {
            self.expect = iter.as_str();
            Ok(())
        } else {
            Err(core::fmt::Error {})
        }
    }
}

fn pass<W: Write>(text: &str, sink: &mut W) -> core::fmt::Result {
    let pending_slice = text;
    let mut delegate = pending_slice.chars();
    let mut code_unit_iter = delegate.as_str().as_bytes().iter();
    loop {
        if let Some(&b) = code_unit_iter.next() {
            if b < 0xCC {
                continue;
            }
            let remaining = pending_slice.get(pending_slice.len() - code_unit_iter.as_slice().len() - 1..).unwrap();
            delegate = remaining.chars();
            break;
        }
        return sink.write_str(pending_slice);
    }
    let upcoming = delegate.next().unwrap();
    let mut consumed = pending_slice[..pending_slice.len() - delegate.as_str().len() - upcoming.len_utf8()].chars();
    let last = consumed.next_back().unwrap();
    sink.write_str(consumed.as_str())?;
    sink.write_char(last)?;
    sink.write_char(upcoming)?;
    sink.write_str(delegate.as_str())
}

fn up_to(text: &str) -> usize {
    let mut sink = Sink { expect: text };
    let _ = pass(text, &mut sink);
    text.len() - sink.expect.len()
}

fn main() {
    let t = "abc\u{301}def";
    println!("{} {}", up_to("plain ascii"), up_to(t));
    let mut it = t.chars();
    it.next();
    println!("{}", core::ptr::eq(it.as_str().as_ptr(), t[1..].as_ptr()));
    let mut c = t[..3].chars();
    c.next_back();
    println!("{} {:?}", core::ptr::eq(c.as_str().as_ptr(), t.as_ptr()), c.as_str());
    let g = t.get(2..).unwrap();
    println!("{}", core::ptr::eq(g.as_ptr(), t[2..].as_ptr()));
}
