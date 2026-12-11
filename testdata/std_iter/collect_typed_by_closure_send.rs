// A channel pair whose element type comes only from an unsuffixed literal sent
// inside a closure: collected through a user Iterator into Vec<i32> (the
// literal's i32 fallback), as in crossbeam's channel probe.
use std::cell::RefCell;
use std::rc::Rc;

struct Sender<T> {
    q: Rc<RefCell<Vec<T>>>,
}
struct Receiver<T> {
    q: Rc<RefCell<Vec<T>>>,
}
impl<T> Clone for Sender<T> {
    fn clone(&self) -> Self {
        Sender { q: self.q.clone() }
    }
}
impl<T> Sender<T> {
    fn send(&self, v: T) -> Result<(), ()> {
        self.q.borrow_mut().push(v);
        Ok(())
    }
}
struct Iter<'a, T> {
    r: &'a Receiver<T>,
    i: usize,
}
impl<'a, T: Clone> Iterator for Iter<'a, T> {
    type Item = T;
    fn next(&mut self) -> Option<T> {
        let v = self.r.q.borrow().get(self.i).cloned();
        self.i += 1;
        v
    }
}
impl<T: Clone> Receiver<T> {
    fn iter(&self) -> Iter<'_, T> {
        Iter { r: self, i: 0 }
    }
    fn all(&self) -> Vec<T> {
        self.q.borrow().clone()
    }
}
fn unbounded<T>() -> (Sender<T>, Receiver<T>) {
    let q = Rc::new(RefCell::new(Vec::new()));
    (Sender { q: q.clone() }, Receiver { q })
}
fn scope<F: FnOnce(&u8) -> R, R>(f: F) -> Result<R, ()> {
    Ok(f(&0))
}

fn main() {
    let (tx, rx) = unbounded();
    scope(|_s| {
        for i in 0..4 {
            let tx = tx.clone();
            (move |_: u8| tx.send(i * 10).unwrap())(0);
        }
    })
    .unwrap();
    let got: Vec<i32> = rx.iter().collect();
    println!("{:?}", got);
}
