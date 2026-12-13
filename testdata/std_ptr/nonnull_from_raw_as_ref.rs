// NonNull::new_unchecked(raw as *mut T).as_ref() is &T (tokio's task
// waker), while a raw pointer's as_ref is Option<&T>.
use std::ptr::NonNull;
use std::sync::atomic::{AtomicUsize, Ordering};

struct State(AtomicUsize);
impl State {
    fn ref_inc(&self) -> usize {
        self.0.fetch_add(1, Ordering::Relaxed) + 1
    }
}

struct Header {
    state: State,
}

unsafe fn clone_waker(ptr: *const ()) -> usize {
    let header = unsafe { NonNull::new_unchecked(ptr as *mut Header) };
    unsafe { header.as_ref() }.state.ref_inc()
}

fn main() {
    let h = Header { state: State(AtomicUsize::new(1)) };
    let p = &h as *const Header as *const ();
    println!("{}", unsafe { clone_waker(p) });
    println!("{}", unsafe { clone_waker(p) });
    let raw: *const Header = &h;
    println!("{}", unsafe { raw.as_ref() }.map(|x| x.state.0.load(Ordering::Relaxed)).unwrap_or(0));
}
