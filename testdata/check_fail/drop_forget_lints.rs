// dropping_copy_types / forgetting_copy_types and dropping_references /
// forgetting_references: `std::mem::drop`/`forget` of a Copy value (scalar,
// unit, tuple, array, Option, a user type deriving Copy) or of a reference.
#![deny(dropping_copy_types, forgetting_copy_types, dropping_references, forgetting_references)]
#![allow(unused)]
use std::mem::{drop, forget};
#[derive(Clone, Copy)]
struct C;
struct N;
fn main() {
    let y = 1;
    drop(3.2);
    drop(y);
    std::mem::drop(C);
    core::mem::forget(y);
    forget(C);
    let s = String::new();
    drop(&s);
    forget(&s);
    let r = &s;
    drop(r);
    let t = (1, 2);
    drop(t);
    drop(());
    let o: Option<u8> = None;
    drop(o);
    let m = &mut 5;
    drop(m);
    // fine: owned values that are not Copy
    drop(N);
    drop(s);
    drop(Some(N));
    drop(vec![1]);
}
