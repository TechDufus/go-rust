//~ E0503 E0506 E0499 E0502
fn main() {
    let c = std::env::args().count() > 5;
    let mut x = 1;
    if c {
        let r = &mut x;
        x += 1; // E0503
        *r += 1;
    }
    for _ in 0..2 {
        let r = &x;
        x = 2; // E0506
        println!("{}", r);
    }
    let f = || {
        let mut y = 1;
        let r = &mut y;
        let z = &mut y; // E0499
        *r += 1;
        *z += 1;
    };
    f();
    match c {
        true => {
            let s = &mut x;
            let t = &x; // E0502
            *s += 1;
            println!("{}", t);
        }
        false => {}
    }
    if c {
        let r = &mut x;
        *r += 1;
    }
    x += 1; // fine: r ended with its branch
    println!("{}", x);
}
