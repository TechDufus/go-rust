use std::io::{self, BufRead, BufReader, Read};

fn main() {
    let mut buf = Vec::new();
    let n = io::stdin().lock().read_to_end(&mut buf).unwrap();
    println!("read_to_end: {}", n);
    let newlines = buf.iter().filter(|&&b| b == b'\n').count();
    let spaces = buf.iter().filter(|&&b| b == b' ').count();
    println!("newlines={} spaces={}", newlines, spaces);
    println!("first bytes: {:?}", &buf[..5]);
    println!("last byte: {:?}", buf.last());

    let data: &[u8] = b"one\ntwo\r\nthree";
    let mut reader = BufReader::new(data);
    let mut line = "".to_string();
    while reader.read_line(&mut line).unwrap() > 0 {
        println!("{:?}", line);
        line = "".to_string();
    }

    let lines: Vec<String> = BufReader::new(&b"a\nb\n\nc"[..]).lines().map(|l| l.unwrap()).collect();
    println!("{:?}", lines);

    let mut r = &b"hello world"[..];
    let mut four = [0u8; 4];
    r.read_exact(&mut four).unwrap();
    println!("{:?}", four);
    let mut rest = Vec::new();
    r.read_to_end(&mut rest).unwrap();
    println!("{:?}", rest);
    let err = r.read_exact(&mut four).unwrap_err();
    println!("{:?} {}", err.kind(), err);

    let mut cursor = io::Cursor::new(b"k1=v1;k2=v2;".to_vec());
    let mut chunk = Vec::new();
    while cursor.read_until(b';', &mut chunk).unwrap() > 0 {
        println!("chunk {:?}", chunk);
        chunk.clear();
    }
    println!("pos {}", cursor.position());

    let parts: Vec<Vec<u8>> = BufReader::new(&b"x,y,z"[..]).split(b',').map(|p| p.unwrap()).collect();
    println!("{:?}", parts);

    let mut by = (&b"abc"[..]).bytes();
    println!("{:?} {:?}", by.next().map(|b| b.unwrap()), by.count());
}
