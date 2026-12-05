//~ E0369
use std::ops::Add;

struct NoOps(i32);
#[derive(PartialEq, PartialOrd)]
struct Cmp(i32);
#[derive(Clone, Copy)]
struct V(i32);
impl Add for V {
    type Output = V;
    fn add(self, o: V) -> V {
        V(self.0 + o.0)
    }
}

fn main() {
    let (a, b) = (NoOps(1), NoOps(2));
    let _ = a == b; // E0369: no PartialEq
    let _ = NoOps(1) + NoOps(2); // E0369: no Add
    let _ = Cmp(1) < Cmp(2); // fine: derived
    let _ = &Cmp(1) == &Cmp(2); // fine: through references
    let _ = V(1) + V(2); // fine: impl Add
    let _ = V(1) * V(2); // E0369: no Mul
}
