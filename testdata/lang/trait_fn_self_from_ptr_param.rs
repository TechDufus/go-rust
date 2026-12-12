// `Latch::set(&x)` with `unsafe fn set(this: *const Self)` (rayon-core): Self
// comes from the argument through the reference-to-pointer coercion.
use std::cell::Cell;

trait Latch {
    unsafe fn set(this: *const Self);
}

struct LockLatch {
    v: Cell<u32>,
}

impl Latch for LockLatch {
    unsafe fn set(this: *const Self) {
        (*this).v.set((*this).v.get() + 1);
    }
}

struct Info {
    primed: LockLatch,
}

fn main() {
    let infos = vec![Info { primed: LockLatch { v: Cell::new(0) } }, Info { primed: LockLatch { v: Cell::new(10) } }];
    unsafe {
        Latch::set(&infos[1].primed);
        Latch::set(&infos[1].primed);
        <LockLatch as Latch>::set(&infos[0].primed);
    }
    println!("{} {}", infos[0].primed.v.get(), infos[1].primed.v.get());
}
