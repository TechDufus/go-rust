// [T; N]::reverse in place: locals, an empty array, a `ref mut` array inside
// an enum variant (regex-syntax Utf8Sequence), owned elements.
#[derive(Clone, Copy, Debug)]
struct R {
    lo: u8,
    hi: u8,
}

#[derive(Debug)]
enum Seq {
    One([R; 1]),
    Two([R; 2]),
}

impl Seq {
    fn reverse(&mut self) {
        match *self {
            Seq::One(_) => {}
            Seq::Two(ref mut x) => x.reverse(),
        }
    }
}

fn main() {
    let mut a = [1, 2, 3, 4, 5];
    a.reverse();
    println!("{:?}", a);
    let mut e: [u8; 0] = [];
    e.reverse();
    println!("{:?}", e);
    let mut s = Seq::Two([R { lo: 0, hi: 1 }, R { lo: 2, hi: 3 }]);
    s.reverse();
    println!("{:?}", s);
    let mut o = Seq::One([R { lo: 5, hi: 6 }]);
    o.reverse();
    println!("{:?}", o);
    let mut strs = [String::from("x"), String::from("y")];
    strs.reverse();
    println!("{:?}", strs);
}
