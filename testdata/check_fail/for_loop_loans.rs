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
    // fine: the iterator is not used again after a break or return
    let mut g = vec![1];
    for x in g.iter() {
        if *x == 1 { g.push(2); break; }
    }
    let mut h = vec![1];
    for x in h.iter() {
        let _ = x;
        h.push(3);
        break;
    }
    // ...but continue resumes it
    let mut k = vec![1];
    for x in k.iter() {
        if *x == 1 { k.push(2); continue; }
    }
}
