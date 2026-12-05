use std::io::{self, BufRead, BufReader, Read, Write};

struct Counter {
    left: u8,
}

impl Read for Counter {
    fn read(&mut self, buf: &mut [u8]) -> io::Result<usize> {
        if self.left == 0 || buf.is_empty() {
            return Ok(0);
        }
        buf[0] = b'0' + self.left;
        self.left -= 1;
        Ok(1)
    }
}

fn count_lines<R: BufRead>(r: R) -> usize {
    r.lines().count()
}

fn main() {
    let stdin = io::stdin();
    let mut reader = BufReader::new(stdin.lock());
    let mut header = "".to_string();
    reader.read_line(&mut header).unwrap();
    println!("header = {:?}", header);

    let mut lines = reader.lines();
    let first = lines.next().unwrap().unwrap();
    println!("first = {:?}", first);
    let second = lines.next().unwrap().unwrap();
    println!("second = {:?}", second);
    let rest: Vec<String> = lines.map(|l| l.unwrap()).collect();
    println!("rest = {:?}", rest);

    println!("{}", count_lines(BufReader::new(&b"x\ny\nz\n"[..])));
    println!("{}", count_lines(io::Cursor::new("p\nq")));

    let mut taken = Vec::new();
    (&b"abcdefgh"[..]).take(3).read_to_end(&mut taken).unwrap();
    println!("{:?}", taken);

    let mut chained = Vec::new();
    (&b"ab"[..]).chain(&b"cd"[..]).read_to_end(&mut chained).unwrap();
    println!("{:?}", chained);

    let mut out = Vec::new();
    BufReader::new(Counter { left: 4 }).read_to_end(&mut out).unwrap();
    println!("{:?}", out);

    let mut cur = io::Cursor::new(vec![1u8, 2, 3, 4, 5]);
    let mut two = [0u8; 2];
    cur.read_exact(&mut two).unwrap();
    println!("{:?} pos={}", two, cur.position());
    cur.set_position(4);
    let mut rest = Vec::new();
    cur.read_to_end(&mut rest).unwrap();
    println!("{:?}", rest);

    let mut w = io::BufWriter::new(io::stdout());
    for i in 0..3 {
        writeln!(w, "buffered {}", i).unwrap();
    }
    w.flush().unwrap();
    println!("done");
}
