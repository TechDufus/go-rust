//~ E0499 E0502
// The iterator of a for loop holds its loans (also through lazy adapters)
// for the whole body.
fn main() {
    let mut xs = vec![1, 2];
    for x in &mut xs {
        xs.push(*x);
    }
    let mut v = vec![1];
    for x in v.iter() {
        v.push(*x);
    }
    let mut w = vec![1];
    for x in w.iter_mut() {
        let _ = w.len();
        *x += 1;
    }
    let mut s = String::new();
    for c in s.chars() {
        s.push(c);
    }
    // fine: copies, clones, reading during a shared loop, other locals
    let mut a = vec![1];
    for x in a.clone().iter() { a.push(*x); }
    let b = vec![1];
    for x in b.iter() { let _ = b.len() + *x; }
    let mut c = vec![1];
    let d = vec![2];
    for x in d.iter() { c.push(*x); }
    let mut n = vec![1];
    for i in 0..n.len() { n.push(i); }
    let mut e = vec![1];
    for (_i, x) in e.iter().enumerate() { e.push(*x); }
    let mut f = vec![1];
    for x in f.iter().cloned().collect::<Vec<i32>>() { f.push(x); }
}
