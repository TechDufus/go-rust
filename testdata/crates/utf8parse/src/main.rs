use utf8parse::{Parser, Receiver};

#[derive(Default)]
struct Collect {
    out: String,
    invalid: usize,
}

impl Receiver for Collect {
    fn codepoint(&mut self, c: char) {
        self.out.push(c);
    }
    fn invalid_sequence(&mut self) {
        self.invalid += 1;
        self.out.push('\u{fffd}');
    }
}

fn decode(bytes: &[u8]) -> (String, usize) {
    let mut p = Parser::new();
    let mut r = Collect::default();
    for b in bytes {
        p.advance(&mut r, *b);
    }
    (r.out, r.invalid)
}

fn main() {
    println!("{:?}", decode("hello".as_bytes()));
    println!("{:?}", decode("héllo wörld".as_bytes()));
    println!("{:?}", decode("日本語 \u{1F980} ok".as_bytes()));
    println!("{:?}", decode(&[0x68, 0xff, 0x69]));
    println!("{:?}", decode(&[0xe2, 0x82]));
    println!("{:?}", decode(&[0xe2, 0x82, 0xac, 0x80, 0x41]));
    println!("{:?}", decode(&[0xc0, 0x80]));
    println!("{:?}", decode(&[0xf0, 0x9f, 0xa6, 0x80]));
    println!("{:?}", decode(&[0xed, 0xa0, 0x80]));
    println!("{:?}", decode(&[0xf4, 0x90, 0x80, 0x80]));
    let mut p = Parser::new();
    let mut r = Collect::default();
    for chunk in "a€𝄞".as_bytes().chunks(2) {
        for b in chunk {
            p.advance(&mut r, *b);
        }
        println!("chunk -> {:?}", r.out);
    }
    let all: Vec<u8> = (0u8..=255).collect();
    let (s, bad) = decode(&all);
    println!("{} {}", s.chars().count(), bad);
}
