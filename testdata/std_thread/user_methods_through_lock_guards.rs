// User `&self` / `&mut self` methods called through MutexGuard / RwLock
// guards autoderef to the protected value, also through a user Mutex
// wrapper returning std's guard (crossbeam-channel SyncWaker::register).
use std::sync::{Mutex, RwLock};
struct W { v: Vec<u32> }
impl W { fn n(&self) -> usize { self.v.len() } fn add(&mut self, x: u32) { self.v.push(x) } }
fn guards() {
    let m = Mutex::new(W { v: vec![1] });
    println!("{}", m.lock().unwrap().n());
    {
        let mut g = m.lock().unwrap();
        g.add(5);
        println!("{}", g.n());
    }
    m.lock().unwrap().add(6);
    let r = RwLock::new(W { v: vec![] });
    r.write().unwrap().add(1);
    println!("{} {}", m.lock().unwrap().n(), r.read().unwrap().n());
}
mod utils {
    pub(crate) struct Mutex<T>(std::sync::Mutex<T>);
    impl<T> Mutex<T> {
        pub(crate) fn new(t: T) -> Mutex<T> {
            Self(std::sync::Mutex::new(t))
        }
        pub(crate) fn lock(&self) -> std::sync::MutexGuard<'_, T> {
            self.0.lock().unwrap_or_else(|e| e.into_inner())
        }
    }
}

mod waker {
    use crate::utils::Mutex;
    pub(crate) struct Waker {
        selectors: Vec<u32>,
    }
    impl Waker {
        pub(crate) fn new() -> Self {
            Waker { selectors: Vec::new() }
        }
        pub(crate) fn register(&mut self, oper: u32) {
            self.selectors.push(oper);
        }
    }
    pub(crate) struct SyncWaker {
        inner: Mutex<Waker>,
    }
    impl SyncWaker {
        pub(crate) fn new() -> Self {
            SyncWaker { inner: Mutex::new(Waker::new()) }
        }
        pub(crate) fn register(&self, oper: u32) -> usize {
            let mut inner = self.inner.lock();
            inner.register(oper);
            inner.selectors.len()
        }
    }
}

fn main() {
    guards();
    let w = waker::SyncWaker::new();
    w.register(3);
    println!("{}", w.register(4));
}
