// RefCell::default() / Cell::default() typed by the struct field or the
// let annotation they initialize (tokio's Defer { deferred: RefCell::default() }).
use std::cell::{Cell, RefCell};

struct Defer {
    deferred: RefCell<Vec<String>>,
    n: Cell<u8>,
}

impl Defer {
    fn new() -> Defer {
        Defer { deferred: RefCell::default(), n: Cell::default() }
    }
}

fn main() {
    let d = Defer::new();
    d.deferred.borrow_mut().push("w".to_string());
    d.n.set(3);
    let r: RefCell<Option<u64>> = RefCell::default();
    println!("{:?} {} {:?}", d.deferred.borrow(), d.n.get(), r.borrow());
}
