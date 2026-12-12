// AtomicPtr<Box<dyn Any>> (rayon-core's ScopeBase panic slot): `ptr::null_mut()`
// typed by a later compare_exchange, `*mut Box<dyn Any>` pointing at the box,
// and ManuallyDrop::drop running the drop glue in place.
use std::any::Any;
use std::mem::ManuallyDrop;
use std::ptr;
use std::sync::atomic::{AtomicPtr, Ordering};

struct Scope {
    panic: AtomicPtr<Box<dyn Any + Send + 'static>>,
}

impl Scope {
    fn job_panicked(&self, err: Box<dyn Any + Send + 'static>) {
        let nil = ptr::null_mut();
        let mut err = ManuallyDrop::new(Box::new(err));
        let err_ptr: *mut Box<dyn Any + Send + 'static> = &mut **err;
        if self.panic.compare_exchange(nil, err_ptr, Ordering::Release, Ordering::Relaxed).is_ok() {
            println!("stored");
        } else {
            unsafe { ManuallyDrop::drop(&mut err) };
            println!("dropped");
        }
    }
}

fn main() {
    let s = Scope { panic: AtomicPtr::new(ptr::null_mut()) };
    s.job_panicked(Box::new(5u8));
    s.job_panicked(Box::new("x"));
    let p = s.panic.load(Ordering::Acquire);
    let b = unsafe { Box::from_raw(p) };
    println!("{}", (**b).is::<u8>());
}
