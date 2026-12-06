// unused_mut: a `mut` binding (let, closure or fn parameter, `mut self`,
// a late-initialized `let mut x;` assigned once) never mutated through its
// own mutability. Mutations through a reference do not need it.
#![deny(unused_mut)]
struct P {
    x: i32,
}
impl P {
    fn bump(&mut self) {
        self.x += 1;
    }
    fn get(&self) -> i32 {
        self.x
    }
}
fn takes(_: &mut i32) {}
fn main() {
    let mut a = 1;
    (move || println!("{}", a))();
    let mut r = &mut 0;
    *r = 1;
    let mut s = String::from("x");
    let _ = s.len();
    let mut p = P { x: 0 };
    let _ = p.get();
    vec![(42, 22)].iter().map(|(mut x, _y)| ()).count();
    // fine: each binding is mutated through its own mutability
    let mut b = 1;
    b += 1;
    let mut c = vec![1];
    c.push(2);
    let mut d = P { x: 0 };
    d.bump();
    let mut e = (1, 2);
    e.0 = 3;
    let mut f = 0;
    takes(&mut f);
    let mut g = Some(1);
    if let Some(ref mut y) = g {
        *y = 2;
    }
    let mut h = [1, 2];
    h[0] = 3;
    let mut count = 0;
    let mut inc = || count += 1;
    inc();
    let mut it = c.iter();
    let _ = it.next();
    let mut bx = Box::new(1);
    *bx = 2;
    let mut late;
    late = 1;
    late = 2;
    let mut w = String::new();
    use std::fmt::Write;
    write!(w, "{}", 1).unwrap();
    let mut q = vec![3, 1];
    q.sort();
    let mut o = Some(5);
    let _ = o.take();
    let mut m = std::collections::HashMap::new();
    m.insert(1, 2);
    let mut z = 1;
    let zz = &mut z;
    *zz = 3;
    let mut st = P { x: 1 };
    match st {
        P { ref mut x } => *x = 2,
    }
    let _ = (a, r, s, p, b, d, e, f, g, h, bx, late, w, o, z, st, count);
    let mut once;
    once = 1;
    let _ = once;
}
fn p(mut a: u8, mut b: u8) -> u8 {
    b += 1;
    a + b
}
struct S(u8);
impl S {
    fn m(mut self) -> u8 {
        self.0 += 1;
        self.0
    }
    fn n(mut self) -> u8 {
        self.0
    }
}
fn _use() -> u8 {
    p(1, 2) + S(1).m() + S(2).n()
}
