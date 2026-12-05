//~ E0502 E0506
use std::mem::swap;

struct S {
    x: i32,
    y: i32,
}

fn swap_base<'a>(mut t0: &'a mut i32, mut t1: &'a mut i32) {
    let p: &i32 = &*t0;
    swap(&mut t0, &mut t1); // E0502
    *t1 = 22;
    println!("{}", p);
}

fn through_ref(r: &mut S) {
    let a = &mut r.x;
    let b = &mut r.y; // fine: disjoint through the reference
    *a += 1;
    *b += 1;
    let c = &r.x;
    r.x = 3; // E0506
    println!("{}", c);
}

fn reborrow_mut(r: &mut i32) {
    let p = &mut *r;
    *r = 1; // E0506
    *p += 1;
}

fn overwrite<'a>(mut r: &'a mut i32, other: &'a mut i32) {
    let p = &mut *r;
    r = other; // fine: the referent stays borrowed, not r
    *p += 1;
    *r += 1;
}

fn boxed() {
    let mut b = Box::new(1);
    let p = &*b;
    b = Box::new(2); // E0506: assigning drops the old box
    println!("{} {}", p, b);
}

fn shared_reads(r: &S) {
    let a = &r.x;
    let n = r.y + r.x; // fine
    println!("{} {}", a, n);
}

fn main() {
    let mut a = 1;
    let mut b = 2;
    swap_base(&mut a, &mut b);
    let mut s = S { x: 1, y: 2 };
    through_ref(&mut s);
    reborrow_mut(&mut a);
    overwrite(&mut a, &mut b);
    boxed();
    shared_reads(&s);
}
