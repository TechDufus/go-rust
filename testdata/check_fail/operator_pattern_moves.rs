//~ E0382
use std::ops::Add;
fn add<A: Add<B, Output = ()>, B>(lhs: A, rhs: B) {
    lhs + rhs;
    drop(lhs);
    drop(rhs);
}
fn strings() {
    let s = String::from("a");
    let t = s + "b";
    println!("{}", s);
    let n = 1;
    let _m = n + n;
    let _k = n * 2;
    println!("{} {}", t, n);
}
fn iflet_loop() {
    let maybe = Some(vec![true]);
    loop {
        if let Some(thing) = maybe {
            drop(thing);
        }
    }
}
fn iflet_once() {
    let maybe = Some(vec![true]);
    if let Some(thing) = maybe {
        drop(thing);
    }
    drop(maybe);
}
fn iflet_ref() {
    let maybe = Some(vec![true]);
    loop {
        if let Some(ref thing) = maybe {
            drop(thing);
        }
        if let Some(_) = maybe {}
    }
}
fn main() {}
