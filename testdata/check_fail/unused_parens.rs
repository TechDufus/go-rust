//~ noncode:13
#![deny(unused_parens)]
struct S { a: u8 }
fn f(x: u8) -> u8 {
    if (x > 1) { return (x); }
    while (false) {}
    let y = (x + 1);
    let z = (S { a: 1 });
    if (S { a: 1 }).a == x {}
    match (x) { _ => {} }
    let r = (1..2);
    let t = (x,);
    let c = (x as u32);
    f((y));
    let _ = (z.a);
    let _ = (|| 1);
    for _ in (0..3) {}
    let _ = r;
    let _ = t;
    let _ = c;
    (x)
}
fn main() { f(1); }
