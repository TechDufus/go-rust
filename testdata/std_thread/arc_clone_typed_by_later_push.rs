// `let shared = Arc::new(SegQueue::new())` typed only by `s.push(..)` on a
// clone moved into spawned threads: Arc<T> is Clone for any T and derefs to
// T for method calls, also when some user type has its own `clone`
// (crossbeam-queue probe).
use std::sync::{Arc, Mutex};
use std::thread;

struct SegQueue<T> {
    v: Mutex<Vec<T>>,
}
impl<T> SegQueue<T> {
    fn new() -> SegQueue<T> {
        SegQueue { v: Mutex::new(Vec::new()) }
    }
    fn push(&self, t: T) {
        self.v.lock().unwrap().push(t);
    }
    fn pop(&self) -> Option<T> {
        self.v.lock().unwrap().pop()
    }
}

struct Tag(u8);
impl Clone for Tag {
    fn clone(&self) -> Tag {
        Tag(self.0 + 1)
    }
}

fn main() {
    let shared = Arc::new(SegQueue::new());
    println!("{}", Tag(1).clone().0);
    let hs: Vec<_> = (0..4)
        .map(|t| {
            let s = shared.clone();
            thread::spawn(move || {
                for i in 0..250 {
                    s.push(t * 1000 + i);
                }
            })
        })
        .collect();
    for h in hs {
        h.join().unwrap();
    }
    let mut v = Vec::new();
    while let Some(x) = shared.pop() {
        v.push(x);
    }
    v.sort();
    println!("{} {} {}", v.len(), v[0], v[v.len() - 1]);
}
