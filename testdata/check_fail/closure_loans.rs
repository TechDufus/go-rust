//~ E0502 E0506
// Non-move closures hold loans of the locals they capture by reference,
// and creating one borrows its captures (reported at the closure).
fn get(x: &isize) -> isize { *x }
fn set(x: &mut isize) { *x = 4; }
fn a() {
    let mut x = 3;
    let c1 = || x = 4;
    let c2 = || x * 5;
    drop(c1);
}
fn b() {
    let mut x = 3;
    let c1 = || set(&mut x);
    let c2 = || get(&x);
    drop(c1);
}
fn c() {
    let mut x = 3;
    let c1 = || set(&mut x);
    x = 5;
    drop(c1);
}
fn d() {
    let mut v = vec![1];
    let c1 = || v.len();
    v.push(2);
    let _ = c1();
}
// fine: closures no longer used, move closures, shared captures together
fn ok() {
    let mut x = 3;
    let c1 = || x = 4;
    drop(c1);
    let c2 = || x * 5;
    let c3 = || x * 6;
    let _ = (c2(), c3());
    let mut y = 1;
    let m = move || y + 1;
    y = 2;
    let _ = (m(), y);
}
fn main() { a(); b(); c(); d(); ok(); }
