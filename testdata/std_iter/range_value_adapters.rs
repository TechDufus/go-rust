// Iterator adapters and terminals on Range / RangeInclusive values (a
// parenthesized range, a binding, a struct field): all, any, filter+count,
// map+collect, sum, max, fold.
struct ByteSet {
    bits: [bool; 256],
}

impl ByteSet {
    fn contains_range(&self, start: u8, end: u8) -> bool {
        (start..=end).all(|b| self.bits[b as usize])
    }
}

struct Span {
    r: std::ops::Range<usize>,
}

fn main() {
    let mut bits = [false; 256];
    for b in 10..=20 {
        bits[b] = true;
    }
    let s = ByteSet { bits };
    println!("{} {} {}", s.contains_range(10, 20), s.contains_range(9, 12), s.contains_range(255, 255));
    let r = 1..5;
    println!("{} {}", r.clone().any(|x| x == 4), r.clone().filter(|x| x % 2 == 0).count());
    let sp = Span { r: 3..9 };
    let v: Vec<usize> = sp.r.clone().map(|x| x * 10).collect();
    println!("{:?} {}", v, sp.r.clone().sum::<usize>());
    let ri = 2u32..=5;
    println!("{:?} {:?}", ri.clone().max(), ri.clone().fold(0, |a, b| a * 10 + b));
}
