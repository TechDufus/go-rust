use crossbeam_epoch::{self as epoch, Atomic, Collector, Owned, Shared};
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;

struct Noisy(Arc<AtomicUsize>, i32);
impl Drop for Noisy {
    fn drop(&mut self) {
        self.0.fetch_add(1, Ordering::SeqCst);
    }
}

fn main() {
    let a = Atomic::new(10);
    let guard = &epoch::pin();
    let p = a.load(SeqCst, guard);
    println!("{:?} {}", unsafe { p.as_ref() }, p.is_null());
    let old = a.swap(Owned::new(20), SeqCst, guard);
    println!("{:?}", unsafe { old.as_ref() });
    unsafe { guard.defer_destroy(old) };
    let cur = a.load(SeqCst, guard);
    println!("{:?}", unsafe { cur.deref() });
    let r = a.compare_exchange(cur, Owned::new(30), SeqCst, SeqCst, guard);
    println!("{}", r.is_ok());
    let stale = a.compare_exchange(cur, Owned::new(40), SeqCst, SeqCst, guard);
    println!("{}", stale.is_err());
    unsafe { guard.defer_destroy(cur) };
    let null: Shared<i32> = Shared::null();
    println!("{}", null.is_null());
    println!("{}", unsafe { a.load(SeqCst, guard).deref() });
    guard.flush();

    let collector = Collector::new();
    let handle = collector.register();
    let drops = Arc::new(AtomicUsize::new(0));
    {
        let g = handle.pin();
        for i in 0..5 {
            let n = Owned::new(Noisy(drops.clone(), i)).into_shared(&g);
            unsafe { g.defer_destroy(n) };
        }
        println!("pinned={}", handle.is_pinned());
    }
    for _ in 0..100 {
        handle.pin().flush();
    }
    println!("pinned={} drops={}", handle.is_pinned(), drops.load(Ordering::SeqCst));
    println!("{}", Noisy(drops.clone(), 1).1);
    let boxed: Atomic<String> = Atomic::new("end".to_string());
    let owned = unsafe { boxed.into_owned() };
    println!("{}", *owned);
}
