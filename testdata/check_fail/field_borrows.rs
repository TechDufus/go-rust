//~ E0499 E0506 E0502
struct P {
    x: i32,
    y: i32,
    v: Vec<i32>,
}

fn main() {
    let mut p = P { x: 1, y: 2, v: vec![1] };
    let a = &mut p.x;
    let b = &mut p.y; // fine: disjoint fields
    *a += 1;
    *b += 1;

    let c = &mut p.x;
    let d = &mut p.x; // E0499
    *c += 1;
    *d += 1;

    let e = &p.y;
    p.y = 7; // E0506
    println!("{}", e);

    let f = &mut p.v;
    let n = p.x; // fine: other field
    f.push(n);

    let g = &p.x;
    let h = &mut p; // E0502
    h.y = 1;
    println!("{}", g);

    let mut t = (1, String::new());
    let r0 = &mut t.0;
    let r1 = &mut t.1; // fine
    *r0 += 1;
    r1.push('a');

    let mut arr = [1, 2];
    let i0 = &mut arr[0];
    let i1 = &mut arr[1]; // E0499: indexing borrows the whole array
    *i0 += 1;
    *i1 += 1;

    let q = &mut p;
    let qx = &mut q.x;
    let qy = &mut q.y; // fine: through a reference, still disjoint
    *qx += 1;
    *qy += 1;

    let k = &p.v;
    p.v.push(3); // E0502
    println!("{:?}", k);
}
