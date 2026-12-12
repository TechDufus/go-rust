// `let mut seed = 0; .. seed = hasher.finish();` (rayon-core's XorShift64Star):
// Hasher::finish's u64 types the literal.
use std::cell::Cell;
use std::collections::hash_map::DefaultHasher;
use std::hash::Hasher;
use std::sync::atomic::{AtomicUsize, Ordering};

struct X {
    state: Cell<u64>,
}

impl X {
    fn new() -> Self {
        let mut seed = 0;
        while seed == 0 {
            let mut hasher = DefaultHasher::new();
            static COUNTER: AtomicUsize = AtomicUsize::new(0);
            hasher.write_usize(COUNTER.fetch_add(1, Ordering::Relaxed));
            seed = hasher.finish();
        }
        X { state: Cell::new(seed) }
    }
}

fn main() {
    let x = X::new();
    println!("{}", x.state.get() != 0);
}
