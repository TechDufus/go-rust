// The deprecated ATOMIC_*_INIT constants initialize statics.
#![allow(deprecated)]
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering, ATOMIC_BOOL_INIT, ATOMIC_USIZE_INIT};

static COUNT: AtomicUsize = ATOMIC_USIZE_INIT;
static FLAG: AtomicBool = ATOMIC_BOOL_INIT;

fn main() {
    let a = COUNT.fetch_add(1, Ordering::Relaxed);
    let b = COUNT.fetch_add(1, Ordering::Relaxed);
    FLAG.store(true, Ordering::SeqCst);
    println!("{} {} {} {}", a, b, COUNT.load(Ordering::Relaxed), FLAG.load(Ordering::SeqCst));
}
