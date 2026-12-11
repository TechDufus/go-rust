// `Mutex::new(d)` / `Mutex::new(b)` move their argument: a shadowed `d` or a
// boxed value is dropped once, by the mutex.
use std::sync::{Arc, Mutex};

struct D(&'static str);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn make() -> Arc<Mutex<D>> {
    let d = D("a");
    let d = Arc::new(Mutex::new(d));
    println!("made");
    d
}

fn main() {
    let x = make();
    println!("got {}", x.lock().unwrap().0);
    let m = Mutex::new(D("b"));
    let r = std::cell::RefCell::new(D("c"));
    let b = Box::new(D("e"));
    let bb = Mutex::new(b);
    println!("end {} {}", m.lock().unwrap().0, r.borrow().0);
    drop(bb);
}
