// `&Vtable { f: f::<T> }` returned as `&'static Vtable` from a generic fn is
// promoted to one static per instance (tokio's task vtable), and `dst as *mut _`
// passed where the fn pointer takes `*mut ()` casts to `*mut ()`.
use std::ptr::NonNull;

struct Header {
    id: u32,
}

struct Vtable {
    try_read_output: unsafe fn(NonNull<Header>, *mut (), &str),
}

unsafe fn try_read_output<T: std::fmt::Debug + From<u32>>(ptr: NonNull<Header>, dst: *mut (), tag: &str) {
    let out = &mut *(dst as *mut Option<T>);
    *out = Some(T::from(ptr.as_ref().id * 10));
    println!("read {} {:?}", tag, out);
}

fn vtable<T: std::fmt::Debug + From<u32>>() -> &'static Vtable {
    &Vtable { try_read_output: try_read_output::<T> }
}

struct Raw {
    ptr: NonNull<Header>,
    vtable: &'static Vtable,
}

impl Raw {
    unsafe fn read<O>(&self, dst: *mut Option<O>, tag: &str) {
        let vtable = self.vtable;
        (vtable.try_read_output)(self.ptr, dst as *mut _, tag);
    }
}

fn main() {
    let mut h = Header { id: 4 };
    let r = Raw { ptr: NonNull::from(&mut h), vtable: vtable::<u64>() };
    let mut out: Option<u64> = None;
    unsafe { r.read(&mut out, "a") };
    println!("{:?}", out);
    let mut h2 = Header { id: 6 };
    let r2 = Raw { ptr: NonNull::from(&mut h2), vtable: vtable::<f64>() };
    let mut o2: Option<f64> = None;
    unsafe { r2.read(&mut o2, "b") };
    unsafe { r.read(&mut out, "c") };
    println!("{:?} {:?}", o2, out);
}
