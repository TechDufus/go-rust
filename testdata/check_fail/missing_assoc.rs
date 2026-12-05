//~ E0599
#[derive(Default, Clone)]
struct S;
impl S {
    fn new() -> S {
        S
    }
    const K: u32 = 1;
}
enum E {
    A,
}
trait T {
    fn make() -> Self;
}
impl T for S {
    fn make() -> S {
        S
    }
}

fn main() {
    let _ = S::new(); // fine: inherent
    let _ = S::K; // fine
    let _ = S::make(); // fine: trait item
    let _ = S::default(); // fine: derived
    let _ = E::A; // fine: variant
    let _ = S::build(); // E0599
    let _ = E::B; // E0599: no variant
    let _ = S::LIMIT; // E0599
}
