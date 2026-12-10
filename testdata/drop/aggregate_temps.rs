// Temporaries of aggregates: elements built before a `break` / `continue` /
// `return` in a later element drop on the exit; `&[..]` / `&(..)` let
// initializers live to the scope end; discarded literals and owned receivers
// of `&self` methods drop at the end of their statement.
struct D(u8);
impl Drop for D {
    fn drop(&mut self) {
        print!("d{} ", self.0);
    }
}
struct S {
    a: D,
    b: D,
}
fn take<T>(_t: T) {
    print!("take ");
}
impl S {
    fn first(&self) -> u8 {
        self.a.0
    }
}
fn mk() -> S {
    S { a: D(70), b: D(71) }
}
fn early(n: u8) -> Option<S> {
    let _s = S { a: D(n), b: if n > 50 { return None } else { D(n + 1) } };
    print!("built ");
    None
}

fn main() {
    {
        let _t = (D(1), D(2));
        let _a = [D(3), D(4)];
        let _s = S { a: D(5), b: D(6) };
    }
    println!();
    {
        let _r = &[D(10), D(11)];
        let _q = &(D(12), D(13));
        print!("scope ");
    }
    println!();
    (D(20), D(21));
    [D(22), D(23)];
    println!();
    take([D(30), D(31)]);
    take((D(32), S { a: D(33), b: D(34) }));
    println!();
    early(60);
    println!();
    early(1);
    println!();
    loop {
        let _x = (D(40), { if true { break; } D(41) }, D(42));
    }
    println!();
    for i in 0..2 {
        let _x = [D(50 + i), { if i == 1 { continue; } D(60) }];
        print!("body ");
    }
    {
        let _v = &&(D(80), 0).1;
        let _w = &[D(81), D(82)][0];
        print!("ext ");
    }
    println!();
    println!("{} after", mk().first());
    let n = mk().first() + 1;
    println!("n={}", n);
    println!();
}
