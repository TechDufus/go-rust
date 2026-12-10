// Temporaries drop at the end of their statement, last made first:
// `f(&D(3));`, owned receivers of `&self` methods, a `for` loop's borrowed
// iterable (after the loop); inside an `if` / `match` arm they drop at the
// arm's end.
struct D(u8);
impl Drop for D {
    fn drop(&mut self) {
        print!("d{} ", self.0);
    }
}
impl D {
    fn v(&self) -> u8 {
        self.0
    }
}
fn mk(n: u8) -> D {
    D(n)
}
fn show(d: &D) -> u8 {
    print!("show{} ", d.0);
    d.0
}

fn main() {
    for x in &[D(1), D(2)] {
        print!("it{} ", x.0);
    }
    println!("after-for");
    show(&D(3));
    println!("after-show");
    let n = show(&mk(4)) + mk(5).v();
    println!("n={}", n);
    let c = std::env::args().count() > 5;
    let m = if c { mk(6).v() } else { 0 };
    println!("m={}", m);
    let k = match c {
        true => show(&D(7)),
        false => 1,
    };
    println!("k={}", k);
    let s = String::from("abc");
    let l = (&s.clone()).len();
    println!("l={}", l);
    let mut i = 0;
    while i < show(&D(8)) / 4 {
        i += 1;
    }
    println!("i={}", i);
    println!("{}", mk(9).v());
    println!("end");
}
