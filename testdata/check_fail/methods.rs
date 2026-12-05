//~ E0599
#[derive(Clone, PartialEq)]
struct P {
    x: i32,
}

impl P {
    fn get(&self) -> i32 {
        self.x
    }
}

trait Named {
    fn name(&self) -> String {
        "p".to_string()
    }
}
impl Named for P {}

enum E {
    A,
}

fn main() {
    let p = P { x: 1 };
    // Provided: inherent, derived, trait default, universal methods.
    let q = p.clone();
    let _ = (p.get(), p.eq(&q), p.name());
    let _: P = q.into();
    p.missing(); // E0599
    let e = E::A;
    e.nothing(); // E0599
}
