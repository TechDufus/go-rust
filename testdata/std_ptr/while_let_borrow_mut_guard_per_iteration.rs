// `while let Some(w) = cell.borrow_mut().pop() { .. }`: the RefMut guard of
// the scrutinee drops at the end of each iteration (tokio's Defer::wake).
use std::cell::RefCell;

struct Waker(u32);

impl Waker {
    fn wake(self) {
        println!("wake {}", self.0);
    }
}

struct Defer {
    deferred: RefCell<Vec<Waker>>,
}

impl Defer {
    fn wake(&self) {
        while let Some(waker) = self.deferred.borrow_mut().pop() {
            waker.wake();
        }
    }
}

fn main() {
    let d = Defer { deferred: RefCell::new(vec![Waker(1), Waker(2), Waker(3)]) };
    d.wake();
    d.deferred.borrow_mut().push(Waker(4));
    d.wake();
    let c = RefCell::new(vec![1, 2]);
    while let Some(x) = c.borrow_mut().pop() {
        println!("{}", x);
    }
    println!("{}", c.borrow().len());
}
