// thread::park_timeout returns after the timeout, or early once the thread's
// handle unparks it (crossbeam-channel Context::wait_until).
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

fn main() {
    let start = Instant::now();
    thread::park_timeout(Duration::from_millis(30));
    println!("timed out: {}", start.elapsed() >= Duration::from_millis(25));

    let flag = Arc::new(AtomicBool::new(false));
    let f2 = Arc::clone(&flag);
    let t = thread::spawn(move || {
        while !f2.load(Ordering::SeqCst) {
            thread::park_timeout(Duration::from_secs(5));
        }
        "woken"
    });
    thread::sleep(Duration::from_millis(20));
    flag.store(true, Ordering::SeqCst);
    t.thread().unpark();
    let s = Instant::now();
    println!("{}", t.join().unwrap());
    println!("fast: {}", s.elapsed() < Duration::from_secs(4));
}
