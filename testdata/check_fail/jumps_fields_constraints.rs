//~ E0268 E0267 E0562 E0229 E0616
mod m {
    pub struct S {
        pub a: u8,
        b: u8,
    }
    pub fn s() -> S {
        S { a: 1, b: 2 }
    }
    pub struct T(pub u8, u8);
    pub fn inside() -> u8 {
        s().b + t().1
    }
    pub fn t() -> T {
        T(1, 2)
    }
}
trait Tr {
    type A;
}
fn f() {
    break;
}
fn g() {
    let c = || {
        continue;
    };
    c();
}
fn h(x: impl Fn() -> impl Copy) {}
fn k() {
    let _: impl Copy = 1u8;
}
fn bad<T: Iterator>(_: Vec<u8, Item = u8>) {}
fn main() {
    let s = m::s();
    let _ = s.a;
    let _ = s.b;
    let t = m::t();
    let _ = t.0;
    let _ = t.1;
    loop {
        break;
    }
    'a: {
        break 'a;
    }
    while false {
        let _ = || {};
        continue;
    }
    // fine: private fields inside their module, fields made public
    let _ = m::inside();
    loop {
        let _ = || 1;
        break;
    }
}
mod n {
    pub fn helper() {}
}
impl m::S {
    fn unused(&self) {}
}
