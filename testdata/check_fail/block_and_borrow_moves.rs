//~ E0382
// A one-statement block used by value moves its tail local, and a borrow of
// a moved local is reported at the `&`.
fn main() {
    let x = String::new();
    let _y = {x} + &x;
    let a = String::new();
    let _b = { a };
    let _ = a.len();
    let c = vec![1];
    let _d = unsafe { c };
    drop(c);
    let s = String::new();
    let _a = s;
    let _r = &s;
    // fine: borrows, clones, Copy values, shadowing inside larger blocks
    let e = String::new();
    let _f = { &e };
    let _g = { e.clone() };
    let _ = e.len();
    let n = 1;
    let _m = { n };
    let _ = n + 1;
    let w = String::new();
    let _t = { let w = String::from("inner"); w };
    let _ = w.len();
}
