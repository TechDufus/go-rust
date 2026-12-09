// Evaluation order: a primitive `place op= value` evaluates the value
// first, an overloaded one (including on a generic parameter instantiated
// with a primitive) the place first; struct literal fields run in source
// order, then the `..base` expression.
use std::ops::AddAssign;

struct W<T>(T);

struct Custom;

impl AddAssign<()> for Custom {
    fn add_assign(&mut self, _: ()) {}
}

fn generic<T: AddAssign<T> + Default>(log: &mut Vec<&'static str>) {
    let mut w: W<T> = W(Default::default());
    {
        log.push("lhs");
        w
    }
    .0 += {
        log.push("rhs");
        Default::default()
    };
}

struct S {
    a: u32,
    b: u32,
    c: u32,
}

fn ev(log: &mut Vec<u32>, n: u32) -> u32 {
    log.push(n);
    n
}

fn main() {
    let mut log = vec![];
    let mut w = W(0);
    {
        log.push("lhs");
        w
    }
    .0 += {
        log.push("rhs");
        1
    };
    println!("{:?}", log);

    let mut log = vec![];
    generic::<i32>(&mut log);
    println!("{:?}", log);

    let mut log = vec![];
    let mut c = W(Custom);
    {
        log.push("lhs");
        c
    }
    .0 += {
        log.push("rhs");
    };
    println!("{:?}", log);

    let mut order = vec![];
    let s = S {
        c: ev(&mut order, 3),
        a: ev(&mut order, 1),
        ..S { a: 0, b: ev(&mut order, 2), c: 0 }
    };
    println!("{} {} {} {:?}", s.a, s.b, s.c, order);
}
