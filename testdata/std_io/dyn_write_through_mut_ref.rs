// `&mut Vec<u8>` (and `&mut &mut Vec<u8>`) as `dyn io::Write`: std's
// `impl<W: Write> Write for &mut W` forwards write / write_all / flush
// to the Vec (anstream's Adapter over a borrowed writer).
use std::io::Write;

fn emit(w: &mut dyn Write, s: &str) -> std::io::Result<()> {
    w.write_all(s.as_bytes())?;
    let n = w.write(b"!")?;
    w.flush()?;
    assert_eq!(n, 1);
    Ok(())
}

fn main() {
    let mut buf: Vec<u8> = Vec::new();
    {
        let mut r = &mut buf;
        emit(&mut r, "via &mut Vec").unwrap();
    }
    let boxed: Box<dyn Write> = Box::new(&mut buf);
    drop(boxed);
    let mut other: Vec<u8> = Vec::new();
    emit(&mut &mut other, "x").unwrap();
    println!("{} {:?}", std::str::from_utf8(&buf).unwrap(), other);
}
