// next / next_back / is_empty on Range and RangeInclusive values, held in
// struct fields (aho-corasick ByteClassIter) and locals; empty, bound and
// alternating-end cases.
struct It {
    it: core::ops::Range<usize>,
}

impl Iterator for It {
    type Item = u8;
    fn next(&mut self) -> Option<u8> {
        self.it.next().map(|c| c as u8)
    }
}

struct Els {
    bytes: core::ops::RangeInclusive<u8>,
}

impl Iterator for Els {
    type Item = u8;
    fn next(&mut self) -> Option<u8> {
        while let Some(b) = self.bytes.next() {
            if b % 2 == 0 {
                return Some(b);
            }
        }
        None
    }
}

fn main() {
    let v: Vec<u8> = It { it: 3..7 }.collect();
    println!("{:?}", v);
    let e: Vec<u8> = Els { bytes: 250..=255 }.collect();
    println!("{:?}", e);
    let mut r = 10..13;
    println!("{:?} {:?} {:?}", r.next(), r.next_back(), r);
    let mut ri = 1u8..=2;
    println!("{:?} {:?} {:?} {}", ri.next(), ri.next(), ri.next(), ri.is_empty());
    let mut empty = 5..5;
    println!("{:?} {:?} {}", empty.next(), empty.next_back(), empty.is_empty());
    let mut edge = 126i8..=127;
    println!("{:?} {:?} {:?}", edge.next_back(), edge.next_back(), edge.next());
    let mut both = 0u64..=4;
    let mut out = Vec::new();
    loop {
        match (both.next(), both.next_back()) {
            (Some(a), Some(b)) => out.push((a, b)),
            (Some(a), None) => {
                out.push((a, a));
                break;
            }
            _ => break,
        }
    }
    println!("{:?} {}", out, both.is_empty());
    let mut neg = -3i32..-1;
    println!("{:?} {:?} {:?} {}", neg.next_back(), neg.next(), neg.next(), (2..1).is_empty());
}
