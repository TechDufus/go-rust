// `res.or_else(|err| { ..; opt.as_ref().ok_or(err) }).expect(..)` (rayon-core's
// global_registry): the closure returns a Result, though `.expect` would also
// accept an Option.
use std::ptr;
use std::sync::{Arc, Once};

#[derive(Debug)]
struct Error(u8);

static mut THE: Option<Arc<u32>> = None;
static SET: Once = Once::new();

fn set<F: FnOnce() -> Result<Arc<u32>, Error>>(f: F) -> Result<&'static Arc<u32>, Error> {
    let mut result = Err(Error(1));
    SET.call_once(|| {
        result = f().map(|r: Arc<u32>| unsafe {
            ptr::addr_of_mut!(THE).write(Some(r));
            (*ptr::addr_of!(THE)).as_ref().unwrap_unchecked()
        })
    });
    result
}

fn global() -> &'static Arc<u32> {
    set(|| Ok(Arc::new(7)))
        .or_else(|err| {
            let the = unsafe { &*ptr::addr_of!(THE) };
            the.as_ref().ok_or(err)
        })
        .expect("not initialized")
}

fn main() {
    println!("{}", global());
    println!("{}", global());
}
