// `NonNull::new_unchecked(ptr.cast())` whose target is fixed only by the
// struct field it is stored in (tokio's RawTask::new): the cast reaches the
// repr(C) struct's leading Header.
use std::ptr::NonNull;

#[repr(C)]
struct Header {
    state: u32,
}

#[repr(C)]
struct Cell<T> {
    header: Header,
    task: T,
}

struct RawTask {
    ptr: NonNull<Header>,
}

impl RawTask {
    fn new<T>(task: T) -> RawTask {
        let ptr = Box::into_raw(Box::new(Cell { header: Header { state: 7 }, task }));
        let ptr = unsafe { NonNull::new_unchecked(ptr.cast()) };
        RawTask { ptr }
    }

    fn bump(&mut self) {
        unsafe { self.ptr.as_mut().state += 1 }
    }

    fn state(&self) -> u32 {
        unsafe { self.ptr.as_ref().state }
    }
}

fn main() {
    let mut r = RawTask::new(42u64);
    r.bump();
    println!("{}", r.state());
    let r2 = RawTask::new("x");
    println!("{}", r2.state());
}
