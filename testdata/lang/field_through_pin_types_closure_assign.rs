// `node.waker` on a `Pin<&mut Node>` reaches the field through Pin's
// Deref, so `old_waker = waker.replace(..)` inside a closure types the outer
// `let mut old_waker = None` (tokio's batch_semaphore poll_acquire).
use std::cell::UnsafeCell;

struct Waker(u32);

impl Waker {
    fn will_wake(&self, o: &Waker) -> bool {
        self.0 == o.0
    }
}

impl Clone for Waker {
    fn clone(&self) -> Waker {
        Waker(self.0 + 100)
    }
}

impl Drop for Waker {
    fn drop(&mut self) {
        println!("drop waker {}", self.0);
    }
}

struct Cell2<T>(UnsafeCell<T>);

impl<T> Cell2<T> {
    fn with_mut<R>(&self, f: impl FnOnce(*mut T) -> R) -> R {
        f(self.0.get())
    }
}

struct Node {
    waker: Cell2<Option<Waker>>,
}

fn register(node: std::pin::Pin<&mut Node>, cx: &Waker) {
    let mut old_waker = None;
    node.waker.with_mut(|waker| {
        let waker = unsafe { &mut *waker };
        if waker.as_ref().is_none_or(|w| !w.will_wake(cx)) {
            old_waker = waker.replace(cx.clone());
        }
    });
    println!("registered");
    drop(old_waker);
}

fn main() {
    let mut n = Node { waker: Cell2(UnsafeCell::new(None)) };
    register(std::pin::Pin::new(&mut n), &Waker(1));
    register(std::pin::Pin::new(&mut n), &Waker(2));
    register(std::pin::Pin::new(&mut n), &Waker(102));
    println!("end");
}
