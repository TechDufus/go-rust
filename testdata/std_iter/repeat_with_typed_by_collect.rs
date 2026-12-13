// `iter::repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()))` whose item
// type only the `collect()` target fixes (a Vec, a Box<[T]>, or tokio's
// make_fixed_size argument), and `Box::into_raw` on a boxed slice.
use std::cell::UnsafeCell;
use std::mem::MaybeUninit;

const CAP: usize = 4;

struct Inner<T> {
    buffer: Box<[UnsafeCell<MaybeUninit<T>>; CAP]>,
}

fn make_fixed_size<T>(buffer: Box<[T]>) -> Box<[T; CAP]> {
    assert_eq!(buffer.len(), CAP);
    unsafe { Box::from_raw(Box::into_raw(buffer).cast()) }
}

fn local<T: 'static>() -> Inner<T> {
    let buffer = std::iter::repeat_with(|| UnsafeCell::new(MaybeUninit::uninit()));
    Inner {
        buffer: make_fixed_size(buffer.take(CAP).collect()),
    }
}

fn main() {
    let inner: Inner<String> = local();
    unsafe {
        (*inner.buffer[1].get()).write("one".to_string());
        println!("{}", (*inner.buffer[1].get()).assume_init_ref());
        (*inner.buffer[1].get()).assume_init_drop();
    }
    println!("{}", inner.buffer.len());
}
