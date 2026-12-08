// io::Cursor over Vec<u8>, &[u8], arrays and &mut buffers: Read, BufRead,
// Seek and Write behaviour (positions, overwrite vs extend, zero-fill past
// the end, short reads, EOF errors, negative seeks), plus Debug.
use std::io::{BufRead, Cursor, Read, Seek, SeekFrom, Write};

fn main() {
    let mut c = Cursor::new(vec![1u8, 2, 3, 4, 5]);
    let mut buf = [0u8; 2];
    c.read_exact(&mut buf).unwrap();
    println!("{:?} {}", buf, c.position());
    let mut big = [0u8; 8];
    let n = c.read(&mut big).unwrap();
    println!("{} {:?} {}", n, &big[..n], c.position());
    println!("{}", c.read(&mut big).unwrap());
    c.set_position(1);
    println!("{}", c.read_exact(&mut [0u8; 9]).is_err());
    println!("{}", c.position());
    println!("{:?}", c.seek(SeekFrom::End(-2)).unwrap());
    let mut rest = Vec::new();
    println!("{} {:?}", c.read_to_end(&mut rest).unwrap(), rest);
    println!("{}", c.seek(SeekFrom::Current(-10)).is_err());
    println!("{:?}", c.seek(SeekFrom::Start(9)));
    println!("{:?}", c);
    println!("{:?}", c.get_ref());

    let text = "alpha\nbeta\r\ngamma";
    let mut r = Cursor::new(text.as_bytes());
    let mut line = String::new();
    println!("{} {:?}", r.read_line(&mut line).unwrap(), line);
    let lines: Vec<String> = r.lines().map(|l| l.unwrap()).collect();
    println!("{:?}", lines);
    let mut r2 = Cursor::new(&b"a,b,c"[..]);
    let mut part = Vec::new();
    r2.read_until(b',', &mut part).unwrap();
    println!("{:?} {:?}", part, r2.fill_buf().unwrap());
    r2.consume(2);
    let mut s = String::new();
    r2.read_to_string(&mut s).unwrap();
    println!("{:?}", s);

    let mut w = Cursor::new(Vec::new());
    w.write_all(b"hello").unwrap();
    w.set_position(1);
    w.write_all(b"EY").unwrap();
    w.seek(SeekFrom::End(2)).unwrap();
    w.write_all(b"!").unwrap();
    write!(w, "{}", 7).unwrap();
    println!("{:?} {}", w.get_ref(), w.position());
    println!("{:?}", String::from_utf8_lossy(&w.into_inner()));

    let mut arr = [0u8; 4];
    {
        let mut a = Cursor::new(&mut arr[..]);
        println!("{:?}", a.write(b"abcdef").unwrap());
        println!("{}", a.write_all(b"x").is_err());
    }
    println!("{:?}", arr);
    let mut out = Vec::new();
    {
        let mut v = Cursor::new(&mut out);
        v.write_all(&[9, 8]).unwrap();
    }
    println!("{:?}", out);
}
