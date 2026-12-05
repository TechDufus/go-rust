#[derive(Debug, Clone, Copy, PartialEq)]
enum Dir {
    North,
    East,
    South,
    West,
}

impl Dir {
    fn turn_right(self) -> Dir {
        match self {
            Dir::North => Dir::East,
            Dir::East => Dir::South,
            Dir::South => Dir::West,
            Dir::West => Dir::North,
        }
    }
}

#[derive(Debug)]
enum Expr {
    Num(i64),
    Add(Box<Expr>, Box<Expr>),
    Mul(Box<Expr>, Box<Expr>),
    Neg(Box<Expr>),
}

fn eval(e: &Expr) -> i64 {
    match e {
        Expr::Num(n) => *n,
        Expr::Add(a, b) => eval(a) + eval(b),
        Expr::Mul(a, b) => eval(a) * eval(b),
        Expr::Neg(a) => -eval(a),
    }
}

fn classify(n: i32) -> &'static str {
    match n {
        i32::MIN..=-1 => "negative",
        0 => "zero",
        1 | 2 | 3 => "small",
        x if x % 2 == 0 => "even",
        _ => "odd",
    }
}

fn main() {
    let mut d = Dir::North;
    for _ in 0..5 {
        d = d.turn_right();
    }
    println!("{:?}", d);
    let e = Expr::Add(
        Box::new(Expr::Num(3)),
        Box::new(Expr::Mul(Box::new(Expr::Num(4)), Box::new(Expr::Neg(Box::new(Expr::Num(2)))))),
    );
    println!("{}", eval(&e));
    println!("{:?}", e);
    for n in [-5, 0, 2, 8, 9] {
        println!("{} is {}", n, classify(n));
    }
    let pair = (3, -3);
    match pair {
        (x, y) if x + y == 0 => println!("opposites"),
        (x, _) if x % 2 == 1 => println!("odd first"),
        _ => println!("other"),
    }
    let arr = [1, 2, 3, 4, 5];
    match arr {
        [first, .., last] => println!("{} {}", first, last),
    }
    let v = vec![10, 20, 30];
    match v.as_slice() {
        [] => println!("empty"),
        [one] => println!("one {}", one),
        [a, rest @ ..] => println!("{} then {:?}", a, rest),
    }
    let msg = Some("hi");
    if let Some(m @ "hi") = msg {
        println!("bound {}", m);
    }
    let num = 42u8;
    let r = match num {
        n @ 1..=50 => n as u32 * 2,
        _ => 0,
    };
    println!("{}", r);
    let opt: Option<Option<i32>> = Some(None);
    match opt {
        Some(Some(x)) => println!("x={}", x),
        Some(None) => println!("inner none"),
        None => println!("none"),
    }
    let t = (1, (2, 3), [4, 5]);
    let (a, (b, c), [d2, e2]) = t;
    println!("{}", a + b + c + d2 + e2);
    let ch = 'k';
    let kind = match ch {
        'a' | 'e' | 'i' | 'o' | 'u' => "vowel",
        'a'..='z' => "consonant",
        _ => "other",
    };
    println!("{}", kind);
    println!("{}", matches!(d, Dir::East | Dir::West));
}
