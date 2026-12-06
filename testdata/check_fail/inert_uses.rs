// E0282: an ambiguous binding (`&[]`, a tuple of `vec![]`, `None`) whose only
// later use is `let _ = v;` or argument-less std methods bound to a name
// never used again stays unknown; rustc reports it at the binding.
#![allow(unused)]
fn a() {
    let v = &[];
    let it = v.iter();
}
fn b() {
    let x = (vec![], vec![]);
    let _ = x;
}
fn c() {
    let n = None;
    let _ = n.is_some();
}
// fine: later uses fix the type
fn d() {
    let v = vec![];
    let it = v.iter();
    let w: Vec<&u8> = it.collect();
}
fn e() {
    let v = vec![];
    let _ = v.len();
    let x: Vec<u8> = v;
}
fn f() {
    let n = None;
    let _ = n;
    let m: Option<u8> = n;
}
fn main() {}
