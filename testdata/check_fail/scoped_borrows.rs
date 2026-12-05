//~ E0597
// Borrows of block locals stored in outer locals (directly, in a
// constructor or struct literal, through a holder, or as a borrowing
// method chain) or pushed into an outer collection, used after the block.
struct Foo<'a> { x: &'a i32 }
fn a() {
    let r;
    { let x = 5; r = &x; }
    println!("{}", r);
}
fn b() {
    let mut v: Vec<&i32> = Vec::new();
    { let x = 1; v.push(&x); }
    println!("{:?}", v);
}
fn c() {
    let f;
    { let a = 1; f = Foo { x: &a }; }
    let _ = f.x;
}
fn d() {
    let r: &i32;
    { let y = 2; let t = &y; r = t; }
    let _ = *r;
}
fn e() {
    let s;
    { let line = String::from("a b"); s = line.split(' ').next().unwrap(); }
    let _ = s;
}
fn g() {
    let o;
    { let x = 3; o = Some(&x); }
    let _ = o;
}
// fine
fn h() {
    let r;
    { let x = 5; r = &x; let _ = *r; }
    let y = 1;
    let q;
    { q = &y; }
    let _ = q;
}
// fine: values copied out of the borrow, holders used only inside the block
fn ok1() {
    let n; let c; let first;
    { let line = String::from("a b"); n = line.split(' ').count(); c = line.chars().next().unwrap(); first = line.split(' ').next().unwrap().len(); }
    let _ = (n, c, first);
    let mut out: Vec<i32> = Vec::new();
    { let x = 1; out.push(x); let v = vec![2]; out.push(*v.first().unwrap()); }
    let _ = out;
    let r;
    { let y = 3; let t = &y; let _ = *t; }
    let z = 4;
    { r = Some(&z); }
    let _ = r;
}
fn main() { a(); b(); c(); d(); e(); g(); h(); ok1(); }
