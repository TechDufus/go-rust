// `mut x` binds by value even under default binding modes: assigning to it
// changes the local copy, never the matched value.
fn main() {
    let p = &(1u8, 2u8);
    let (mut a, b) = p;
    a += 1;
    println!("{a} {b} {}", p.0);

    let mut t = (1u8, String::from("s"));
    {
        let r = &mut t;
        let (mut x, _) = r;
        x += 5;
        println!("{x}");
    }
    println!("{} {}", t.0, t.1);

    let q = &(7u8, 8u8);
    let (mut y, _) = q;
    y = 9;
    println!("{y} {}", q.0);

    let v = vec![(1i32, 5i32), (2, 6)];
    for (mut x, y) in &v {
        x *= 10;
        print!("{x} {y} ");
    }
    println!("{:?}", v);

    match &Some(3u32) {
        Some(mut n) => {
            n += 1;
            println!("{n}")
        }
        None => {}
    }
}
