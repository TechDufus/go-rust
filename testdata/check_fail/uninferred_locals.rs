//~ E0282
fn a() {
    let x;
}
fn b() {
    let y = [];
}
fn c() {
    let z = vec![];
}
fn d() {
    [];
}
// fine: each is fixed by a later use or an annotation
fn ok() {
    let p;
    p = 1u8;
    let q = [];
    let _: [u8; 0] = q;
    let mut r = vec![];
    r.push(1u8);
    let s: Vec<u8> = vec![];
    let t;
    if p > 0 {
        t = 1;
    } else {
        t = 2;
    }
    let _ = (s, t);
    let u = [];
    takes(u);
}
fn takes(_: [String; 0]) {}
fn main() {}
