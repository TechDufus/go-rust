// Shapes icu_locale_core relies on: calling an `if` that picks a constructor
// or function (`(if is_err { Err } else { Ok })(v)`), a parse target inferred
// from `.map(Self)` / `.map(Name)` on a one-field tuple struct (also through
// `and_then` and `ok_or`), and `Default` for a `&'static [T]` field.
use std::str::FromStr;

#[derive(Debug, Clone, Copy, PartialEq)]
struct Id(u8, u8);

impl FromStr for Id {
    type Err = ();
    fn from_str(s: &str) -> Result<Self, ()> {
        let b = s.as_bytes();
        if b.len() == 2 { Ok(Id(b[0], b[1])) } else { Err(()) }
    }
}

#[derive(Debug, Clone, Copy, PartialEq)]
struct Sub(Id);

impl Sub {
    fn a(x: &str) -> Option<Self> {
        x.parse().ok().map(Self)
    }
    fn b(s: Option<&str>) -> Option<Self> {
        s.and_then(|x| x.parse().ok().map(Self))
    }
    fn c(x: &str) -> Result<Self, &'static str> {
        x.parse().ok().map(Self).ok_or("bad")
    }
}

#[derive(Debug)]
struct Num(u16);

#[derive(Debug)]
struct P {
    a: u8,
    b: String,
}

fn strict(v: u8) -> Result<P, P> {
    let is_err = v > 3;
    (if is_err { Err } else { Ok })(P { a: v, b: format!("v{}", v) })
}

fn pick(neg: bool, x: i32) -> i32 {
    fn inc(x: i32) -> i32 {
        x + 1
    }
    fn dec(x: i32) -> i32 {
        x - 1
    }
    (if neg { dec } else { inc })(x)
}

#[derive(Debug, Default)]
struct Ext {
    n: u32,
    other: &'static [u8],
    name: &'static str,
}

fn main() {
    println!("{:?} {:?} {:?}", Sub::a("tx"), Sub::b(Some("tx")), Sub::c("tx"));
    println!("{:?} {:?} {:?}", Sub::a("t"), Sub::b(None), Sub::c("xyz"));
    let n: Option<Num> = "300".parse().ok().map(Num);
    println!("{:?}", n);
    let v: Vec<Num> = ["1", "x", "7"].iter().filter_map(|s| s.parse().ok().map(Num)).collect();
    println!("{:?}", v);
    println!("{:?} {:?}", strict(2), strict(5));
    println!("{} {}", pick(true, 10), pick(false, 10));
    let e = Ext { n: 4, ..Default::default() };
    println!("{:?} {} {}", e, e.other.len(), e.other.iter().count());
}
