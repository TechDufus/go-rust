// Arc's raw-pointer API as tokio's waker vtable uses it: as_ptr cast to
// *const (), increment/decrement_strong_count, from_raw (through `as` and
// through .cast()), into_raw; the value drops once at the last count.
use std::sync::Arc;

struct Noisy(u32);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

unsafe fn bump<T>(data: *const ()) {
    unsafe { Arc::<T>::increment_strong_count(data as *const T) };
}

unsafe fn release<T>(data: *const ()) {
    drop(unsafe { Arc::<T>::from_raw(data.cast()) });
}

fn main() {
    let a = Arc::new(Noisy(7));
    let p = Arc::as_ptr(&a).cast::<()>();
    unsafe { bump::<Noisy>(p) };
    println!("strong={}", Arc::strong_count(&a));
    let b: Arc<Noisy> = unsafe { Arc::from_raw(p as *const Noisy) };
    println!("b={} strong={}", b.0, Arc::strong_count(&a));
    drop(b);
    println!("strong={}", Arc::strong_count(&a));
    let raw = Arc::into_raw(Arc::clone(&a));
    println!("strong={} same={}", Arc::strong_count(&a), std::ptr::eq(raw, Arc::as_ptr(&a)));
    unsafe { Arc::decrement_strong_count(raw) };
    println!("strong={}", Arc::strong_count(&a));
    unsafe { bump::<Noisy>(p) };
    unsafe { release::<Noisy>(p) };
    drop(a);
    println!("end");
}
