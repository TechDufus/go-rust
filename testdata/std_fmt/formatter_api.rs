use std::collections::BTreeMap;
use std::fmt::{self, Alignment, Debug, Display, Formatter, Write};

struct Name(&'static str);

impl Display for Name {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.pad(self.0)
    }
}

struct Num(i64);

impl Display for Num {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let n = self.0;
        f.pad_integral(n >= 0, "0x", &format!("{}", if n < 0 { -n } else { n }))
    }
}

struct Flags;

impl Display for Flags {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let align = match f.align() {
            Some(Alignment::Left) => "left",
            Some(Alignment::Right) => "right",
            Some(Alignment::Center) => "center",
            None => "none",
        };
        write!(
            f,
            "w={:?} p={:?} fill={:?} align={} alt={} plus={} minus={} zero={}",
            f.width(),
            f.precision(),
            f.fill(),
            align,
            f.alternate(),
            f.sign_plus(),
            f.sign_minus(),
            f.sign_aware_zero_pad()
        )
    }
}

struct Point {
    x: i32,
    y: i32,
}

impl Debug for Point {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_struct("Point").field("x", &self.x).field("y", &self.y).finish()
    }
}

struct Pair(i32, &'static str);

impl Debug for Pair {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_tuple("Pair").field(&self.0).field(&self.1).finish()
    }
}

struct Bag(Vec<i32>);

impl Debug for Bag {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_list().entries(self.0.iter()).finish()
    }
}

struct Uniq(Vec<i32>);

impl Debug for Uniq {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_set().entries(self.0.iter()).finish()
    }
}

struct Table(BTreeMap<&'static str, i32>);

impl Debug for Table {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_map().entries(self.0.iter().map(|(k, v)| (k, v))).finish()
    }
}

struct Opaque {
    id: u32,
}

impl Debug for Opaque {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.debug_struct("Opaque").field("id", &self.id).finish_non_exhaustive()
    }
}

struct Chars;

impl Display for Chars {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_char('<')?;
        f.write_str("mid")?;
        f.write_char('>')
    }
}

#[derive(Debug)]
struct Derived {
    p: Point,
    pair: Pair,
    bag: Bag,
    t: Table,
}

fn main() {
    println!("[{}] [{:>8}] [{:<8}] [{:^8}] [{:*^9}] [{:.2}]", Name("abc"), Name("abc"), Name("abc"), Name("abc"), Name("abc"), Name("abcdef"));
    println!("[{}] [{:5}] [{:+}] [{:#}] [{:08}] [{:<6}] [{:#08}]", Num(42), Num(42), Num(42), Num(42), Num(-42), Num(7), Num(255));
    println!("{}", Flags);
    println!("{:>10.3}", Flags);
    println!("{:*<7}", Flags);
    println!("{:^+#012.1}", Flags);
    println!("{:-}", Flags);
    println!("{:?}", Point { x: 1, y: -2 });
    println!("{:#?}", Point { x: 1, y: -2 });
    println!("{:?} {:#?}", Pair(3, "s"), Pair(3, "s"));
    println!("{:?}", Bag(vec![1, 2, 3]));
    println!("{:#?}", Bag(vec![1, 2]));
    println!("{:?}", Bag(vec![]));
    println!("{:?} {:?}", Uniq(vec![5, 6]), Uniq(vec![]));
    let mut m = BTreeMap::new();
    m.insert("a", 1);
    m.insert("b", 2);
    println!("{:?}", Table(m.clone()));
    println!("{:#?}", Table(m.clone()));
    println!("{:?} {:#?}", Opaque { id: 9 }, Opaque { id: 9 });
    println!("{} {:>7}|", Chars, Chars);
    println!("{:#?}", Derived { p: Point { x: 0, y: 1 }, pair: Pair(1, "z"), bag: Bag(vec![7]), t: Table(m) });

    let mut s = "".to_string();
    write!(s, "{:>5}|{:<5}|{:^5}", Name("r"), Name("l"), Name("c")).unwrap();
    writeln!(s, "!").unwrap();
    write!(&mut s, "{:?}", Pair(0, "")).unwrap();
    println!("{:?}", s);
    println!("{}", format_args!("{}-{:03}", 1, 2));
    let w = 7;
    let p = 2;
    println!("[{:w$.p$}] [{:>1$}] [{:.*}]", 3.14159, 6, 3, 2.71828);
    println!("{:?} {:?}", format!("{:5}", Name("é")), format!("{:<4}", Name("日本")));
}
