// A Vec::new() used only as `&mut dyn io::Write` (cast, or write! through
// a macro) is a Vec<u8>; write / write_all / flush through the vtable.
use std::io::Write;

fn fill(w: &mut dyn Write) {
    w.write_all(b"z").unwrap();
}

fn main() {
    let mut w = Vec::new();
    write!(&mut w as &mut dyn Write, "a{}", 1).unwrap();
    (&mut w as &mut dyn Write).write_all(b"b").unwrap();
    (&mut w as &mut dyn Write).flush().unwrap();
    let n = (&mut w as &mut dyn Write).write(b"cd").unwrap();
    println!("{:?} {}", w, n);
    // Only through a macro: still a Vec<u8>.
    let mut w2 = Vec::new();
    write!(&mut w2, "{}-{}", 7, 8).unwrap();
    println!("{:?}", w2);
    let mut w3 = Vec::new();
    fill(&mut w3 as &mut dyn Write);
    println!("{:?}", w3);
}
