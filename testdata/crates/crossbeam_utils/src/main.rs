use crossbeam_utils::atomic::AtomicCell;
use crossbeam_utils::sync::{Parker, ShardedLock, WaitGroup};
use crossbeam_utils::{thread, Backoff, CachePadded};
use std::sync::atomic::{AtomicUsize, Ordering};

fn main() {
    let c = AtomicCell::new(5u32);
    println!("{} {}", c.load(), c.swap(7));
    println!("{:?} {:?}", c.compare_exchange(7, 9), c.compare_exchange(7, 11));
    println!("{} {}", c.fetch_add(1), c.into_inner());
    println!("{}", AtomicCell::<u64>::is_lock_free());
    let s = AtomicCell::new((1u8, 2u8));
    s.store((3, 4));
    println!("{:?}", s.take());

    let p = CachePadded::new(42u8);
    println!("{} {}", *p, std::mem::align_of::<CachePadded<u8>>() >= 64);
    println!("{:?}", p);

    let b = Backoff::new();
    for _ in 0..3 {
        b.spin();
    }
    println!("{}", b.is_completed());
    for _ in 0..12 {
        b.snooze();
    }
    println!("{}", b.is_completed());

    let counter = AtomicUsize::new(0);
    let data = vec![1, 2, 3, 4, 5, 6];
    let total = thread::scope(|s| {
        let h1 = s.spawn(|_| data[..3].iter().sum::<i32>());
        let h2 = s.spawn(|_| {
            counter.fetch_add(1, Ordering::SeqCst);
            data[3..].iter().sum::<i32>()
        });
        h1.join().unwrap() + h2.join().unwrap()
    })
    .unwrap();
    println!("{} {}", total, counter.load(Ordering::SeqCst));

    let wg = WaitGroup::new();
    let n = AtomicUsize::new(0);
    std::thread::scope(|s| {
        for _ in 0..4 {
            let wg = wg.clone();
            let n = &n;
            s.spawn(move || {
                n.fetch_add(1, Ordering::SeqCst);
                drop(wg);
            });
        }
    });
    wg.wait();
    println!("{}", n.load(Ordering::SeqCst));

    let p = Parker::new();
    let u = p.unparker().clone();
    u.unpark();
    p.park();
    println!("parked");

    let lock = ShardedLock::new(vec![1, 2]);
    lock.write().unwrap().push(3);
    println!("{:?}", *lock.read().unwrap());
}
