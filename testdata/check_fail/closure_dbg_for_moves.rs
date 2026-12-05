//~ E0382
// Moves by closures (move closures, by-value uses in plain ones), dbg!,
// and a for loop's iterable seen by the loop body.
#[derive(Debug)]
struct NoCopy(usize);
fn move_after_move(x: String) {
    || x;
    let _y = x;
}
fn move_closure(s: String) {
    let c = move || s.len();
    let _ = s.len();
    let _ = c();
}
fn by_value_in_body(s: String) {
    let c = || drop(s);
    let _ = s;
    c();
}
fn dbg_moves() {
    let a = NoCopy(0);
    let _ = dbg!(a);
    let _ = dbg!(a);
}
fn for_consumes() {
    let v = vec![1, 2, 3];
    for _i in v {
        let _ = v.len();
    }
}
// fine: Copy captures, borrowing closures, dbg! of a reference, by_ref loops
fn ok(n: u32, s: String) {
    let c = move || n + 1;
    let _ = (c(), n);
    let r = || s.len();
    let _ = (r(), s.len());
    let a = NoCopy(1);
    let _ = dbg!(&a);
    let _ = a;
    let v = vec![1];
    let mut it = v.iter();
    for _ in it.by_ref() {}
    let _ = it.next();
}
fn iter_consumed() {
    let v = vec![1, 2, 3];
    let mut iter = v.iter();
    for _i in iter {
        iter.next();
    }
}
struct P { x: i32 }
fn projected() {
    let mut c = P { x: 1 };
    (move || { c.x = 2; let _ = c.x; })();
    let _ = c.x;
}
fn main() { projected(); }
