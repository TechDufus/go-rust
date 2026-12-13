// repeat_with collected into an annotated Vec and Box<[T]> of
// UnsafeCell<MaybeUninit<T>> (closure result fixed by the target).
use std::cell::UnsafeCell;
use std::mem::MaybeUninit;

fn main() {
    let b = std::iter::repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()));
    let v: Vec<UnsafeCell<MaybeUninit<String>>> = b.take(3).collect();
    unsafe {
        (*v[0].get()).write("a".to_string());
        println!("{} {}", v.len(), (*v[0].get()).assume_init_ref());
        (*v[0].get()).assume_init_drop();
    }
    let c = std::iter::repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()));
    let w: Box<[UnsafeCell<MaybeUninit<u64>>]> = c.take(2).collect();
    unsafe {
        (*w[1].get()).write(9);
        println!("{} {}", w.len(), (*w[1].get()).assume_init_read());
    }
}
