// `let waker = ..; if let Some(waker) = waker { wakers.push(waker) }`
// (tokio's Semaphore::close): the body's `waker` is the new binding, so it
// says nothing about the outer one's type.
use std::ptr::NonNull;

mod loom {
    pub struct UnsafeCell<T>(std::cell::UnsafeCell<T>);
    impl<T> UnsafeCell<T> {
        pub const fn new(data: T) -> UnsafeCell<T> {
            UnsafeCell(std::cell::UnsafeCell::new(data))
        }
        pub fn with_mut<R>(&self, f: impl FnOnce(*mut T) -> R) -> R {
            f(self.0.get())
        }
    }
}

#[derive(Debug)]
struct Waker(u32);

struct Waiter {
    waker: loom::UnsafeCell<Option<Waker>>,
    n: u32,
}

struct WakeList {
    inner: Vec<Waker>,
}

impl WakeList {
    fn push(&mut self, val: Waker) {
        self.inner.push(val);
    }
}

fn main() {
    let mut ws = vec![
        Box::new(Waiter { waker: loom::UnsafeCell::new(Some(Waker(1))), n: 10 }),
        Box::new(Waiter { waker: loom::UnsafeCell::new(None), n: 20 }),
        Box::new(Waiter { waker: loom::UnsafeCell::new(Some(Waker(3))), n: 30 }),
    ];
    let mut queue: Vec<NonNull<Waiter>> = ws.iter_mut().map(|b| NonNull::from(&mut **b)).collect();
    let mut wakers = WakeList { inner: vec![] };
    loop {
        let Some(mut waiter) = queue.pop() else {
            break;
        };
        let waker = unsafe { waiter.as_mut().waker.with_mut(|waker| (*waker).take()) };
        if let Some(waker) = waker {
            wakers.push(waker);
        }
        println!("{}", unsafe { waiter.as_ref().n });
    }
    println!("{:?}", wakers.inner);
}
