//~ E0506 E0502
fn flatten<'a, 'b, T>(x: &'a &'b T) -> &'a T {
    x
}
fn first(v: &Vec<i32>) -> &i32 {
    &v[0]
}
fn pick<'a, 'b>(a: &'a i32, _b: &'b i32) -> &'a i32 {
    a
}
fn fresh(_v: &Vec<i32>) -> &'static str {
    "s"
}

fn main() {
    let mut x = "original";
    let y = &x;
    let z = &y;
    let w = flatten(z);
    x = "modified"; // E0506
    println!("{}", w);

    let mut v = vec![1];
    let f = first(&v);
    v.push(2); // E0502
    println!("{}", f);

    let mut a = 1;
    let mut b = 2;
    let p = pick(&a, &b);
    b = 5; // fine: p only holds a
    a = 6; // E0506
    println!("{} {}", p, b);

    let mut u = vec![1];
    let s = fresh(&u);
    u.push(3); // fine: 'static
    println!("{} {:?}", s, u);

    let mut m = 1;
    let r = &mut m;
    let r2 = r;
    m = 2; // E0506
    *r2 += 1;
    println!("{}", m);

    let mut n = vec![1];
    let q = first(&n);
    println!("{}", q);
    n.push(4); // fine: q is dead
}
