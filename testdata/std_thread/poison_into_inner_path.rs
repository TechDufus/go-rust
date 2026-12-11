// `.unwrap_or_else(PoisonError::into_inner)`: a path to a generic impl's
// method, instantiated from the error it is called on (crossbeam-channel).
use std::sync::{Mutex, PoisonError};

struct W<T>(T);
impl<T> W<T> {
    fn get(self) -> T {
        self.0
    }
}

fn main() {
    let m = Mutex::new(5);
    let g = m.lock().unwrap_or_else(PoisonError::into_inner);
    println!("{}", *g);
    drop(g);
    let v: Vec<u8> = vec![W(1u8), W(2)].into_iter().map(W::get).collect();
    println!("{:?}", v);
    let s = Some(W("x")).map(W::get);
    println!("{:?}", s);
}
