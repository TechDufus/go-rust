//~ E0277
use std::cell::Cell;
use std::rc::Rc;
use std::thread;
fn require_send<F: Send>(_: F) {}
fn spawned() {
    let rc = Rc::new(1);
    thread::spawn(move || {
        println!("{}", rc);
    });
    // Same predicate (`Rc<i32>: Send`): reported once per function.
    let rc2 = Rc::new(2);
    require_send(move || drop(rc2));
    // Fine: Cell is Send, a Copy local, a field captured precisely.
    let c = Cell::new(1);
    thread::spawn(move || c.get());
    let n = 5;
    thread::spawn(move || n + 1);
}
fn through_local() {
    let rc3 = Rc::new(3u8);
    let f = move || drop(rc3);
    require_send(f);
}
fn main() {
    spawned();
    through_local();
}
