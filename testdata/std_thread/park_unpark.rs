// thread::park / Thread::unpark (once_cell's waiter queue): a token set by
// unpark before or during park wakes it exactly once; JoinHandle::thread.
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;

fn main() {
    let ready = Arc::new(AtomicBool::new(false));
    let r2 = ready.clone();
    let waiter = thread::spawn(move || {
        while !r2.load(Ordering::Acquire) {
            thread::park();
        }
        "woken"
    });
    ready.store(true, Ordering::Release);
    waiter.thread().unpark();
    println!("{}", waiter.join().unwrap());
    thread::current().unpark();
    thread::park();
    println!("token consumed");
}
