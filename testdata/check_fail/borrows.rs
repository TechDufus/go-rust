//~ E0499 E0502 E0506 E0505
fn main() {
    let mut a = vec![1];
    let r = &mut a;
    let r2 = &mut a; // E0499
    r.push(2);
    r2.push(3);

    let mut b = vec![1];
    let s = &b;
    b.push(2); // E0502
    println!("{:?}", s);

    let mut n = 1;
    let m = &n;
    n = 2; // E0506
    println!("{} {}", m, n);

    let owned = String::from("x");
    let o = &owned;
    let moved = owned; // E0505
    println!("{} {}", o, moved);

    // Not errors: the borrow is dead (non-lexical lifetimes).
    let mut c = vec![1];
    let t = &mut c;
    t.push(2);
    c.push(3);
    let mut x = 5;
    let p: *mut i32 = &mut x;
    x += 1;
    let _ = p;
}
