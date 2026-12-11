// LocalKey::try_with (Ok(f(&T))) and a thread_local! declared inside a fn
// body, scoped to that block (crossbeam-channel Context::with).
use std::cell::Cell;

thread_local! {
    static TOP: Cell<u32> = Cell::new(1);
}

fn with_local<R>(f: impl FnOnce(&Cell<Option<u32>>) -> R) -> R {
    std::thread_local! {
        static INNER: Cell<Option<u32>> = Cell::new(Some(7));
    }
    INNER.try_with(|c| f(c)).unwrap_or_else(|_| panic!("gone"))
}

fn main() {
    let r = TOP.try_with(|c| {
        c.set(c.get() + 1);
        c.get()
    });
    println!("{:?}", r);
    println!("{}", with_local(|c| c.take().unwrap_or(0)));
    println!("{}", with_local(|c| c.take().unwrap_or(0)));
    println!("{}", TOP.with(|c| c.get()));
}
