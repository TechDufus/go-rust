use std::fmt;

trait Shape {
    fn area(&self) -> f64;
    fn name(&self) -> String;
}

struct Circle(f64);
struct Rect(f64, f64);

impl Shape for Circle {
    fn area(&self) -> f64 { 3.0 * self.0 * self.0 }
    fn name(&self) -> String { "circle".to_string() }
}
impl Shape for Rect {
    fn area(&self) -> f64 { self.0 * self.1 }
    fn name(&self) -> String { "rect".to_string() }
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

struct Node {
    val: i32,
    next: Option<Box<Node>>,
}

struct Stack {
    head: Option<Box<Node>>,
    len: usize,
}

impl Stack {
    fn new() -> Self { Stack { head: None, len: 0 } }
    fn push(&mut self, v: i32) {
        let old = self.head.take();
        self.head = Some(Box::new(Node { val: v, next: old }));
        self.len += 1;
    }
    fn pop(&mut self) -> Option<i32> {
        self.head.take().map(|n| {
            self.head = n.next;
            self.len -= 1;
            n.val
        })
    }
    fn peek(&self) -> Option<&i32> {
        self.head.as_ref().map(|n| &n.val)
    }
}

impl fmt::Display for Stack {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        let mut cur = &self.head;
        write!(f, "[")?;
        let mut first = true;
        while let Some(n) = cur {
            if !first { write!(f, ", ")?; }
            write!(f, "{}", n.val)?;
            first = false;
            cur = &n.next;
        }
        write!(f, "]")
    }
}

fn make_adder(n: i32) -> Box<dyn Fn(i32) -> i32> {
    Box::new(move |x| x + n)
}

fn main() {
    let shapes: Vec<Box<dyn Shape>> = vec![Box::new(Circle(2.0)), Box::new(Rect(3.0, 4.0))];
    for s in shapes.iter() {
        println!("{} {:.1}", s.name(), s.area());
    }
    let total: f64 = shapes.iter().map(|s| s.area()).sum();
    println!("total {}", total);

    let e = Expr::Add(
        Box::new(Expr::Num(2)),
        Box::new(Expr::Mul(Box::new(Expr::Num(3)), Box::new(Expr::Neg(Box::new(Expr::Num(4)))))),
    );
    println!("{}", eval(&e));
    println!("{:?}", e);

    let mut st = Stack::new();
    for i in 1..=4 { st.push(i * 10); }
    println!("{} len={} peek={:?}", st, st.len, st.peek());
    println!("{:?} {:?}", st.pop(), st.pop());
    println!("{} len={}", st, st.len);

    let b = Box::new(41);
    let c = *b + 1;
    println!("{} {}", b, c);
    let mut bv = Box::new(vec![1, 2]);
    bv.push(3);
    println!("{:?} {}", bv, bv.len());
    let bs: Box<str> = "boxed".into();
    println!("{}", bs);
    let add5 = make_adder(5);
    println!("{}", add5(10));
    let leaked: &'static mut i32 = Box::leak(Box::new(7));
    *leaked += 1;
    println!("{}", leaked);
    let raw = Box::into_raw(Box::new("raw".to_string()));
    let back = unsafe { Box::from_raw(raw) };
    println!("{}", back);
    let nested: Box<Box<i32>> = Box::new(Box::new(3));
    println!("{}", **nested + 1);
    println!("{:?}", Box::new(Some(1)));
}
