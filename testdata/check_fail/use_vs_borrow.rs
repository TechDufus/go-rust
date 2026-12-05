//~ E0503 E0502 E0381
// A mutably borrowed place read by value is a use (E0503); a format macro
// argument or an autoref method receiver is a borrow (E0502). A struct
// update base reads only the fields not written out.
fn id(x: i32) -> i32 {
    x
}

#[derive(Debug)]
struct A {
    a: i32,
    b: Box<i32>,
}

fn arith() {
    let mut a = 1;
    let r = &mut a;
    let _ = a + 1; // E0503
    *r += 1;
}

fn arg() {
    let mut a = 1;
    let r = &mut a;
    let _ = id(a); // E0503
    *r += 1;
}

fn fmt() {
    let mut a = 1;
    let r = &mut a;
    println!("{}", a); // E0502
    *r += 1;
}

fn receiver() {
    let mut v = vec![1];
    let r = &mut v;
    let _ = v.len(); // E0502
    r.push(2);
}

fn update() {
    let mut x = A { a: 1, b: Box::new(2) };
    let p = &mut x.b;
    let y = A { b: Box::new(3), ..x }; // fine: reads only x.a
    **p = 4;
    println!("{:?}", y);

    let mut z = A { a: 1, b: Box::new(2) };
    let q = &mut z;
    let _w = A { b: Box::new(3), ..z }; // E0503
    q.a = 5;

    let u: A;
    let _v = A { a: 1, ..u }; // E0381
}

fn main() {
    arith();
    arg();
    fmt();
    receiver();
    update();
}
