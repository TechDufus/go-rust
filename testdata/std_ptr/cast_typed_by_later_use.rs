// `p.cast()` with no turbofish: U comes from a later use. `NonNull::new_unchecked(
// ptr.cast().as_ptr())` stored in a `NonNull<T>` field (allocator_api2's RawVec),
// and a `let ptr = if .. { NonNull::dangling() } else { ...cast() };` typed by a
// later `Self::f(ptr.as_ptr(), ..)` argument (Box::try_new_uninit_in), ZST included.
use std::mem::{self, MaybeUninit};
use std::ptr::NonNull;

struct RawBuf<T> {
    ptr: NonNull<T>,
    cap: usize,
}

impl<T> RawBuf<T> {
    fn set(&mut self, ptr: NonNull<[T]>, cap: usize) {
        // `cast()`'s target comes from `as_ptr()` wanted as `*mut T`.
        self.ptr = unsafe { NonNull::new_unchecked(ptr.cast().as_ptr()) };
        self.cap = cap;
    }
}

struct Holder<T>(T);

impl<T> Holder<T> {
    fn store(raw: *mut T, v: T) -> *mut T {
        unsafe { raw.write(v) };
        raw
    }

    fn uninit_ptr(v: T) -> *mut T {
        // The let is typed only by the later `ptr.as_ptr()` argument.
        let ptr = if mem::size_of::<T>() == 0 {
            NonNull::dangling()
        } else {
            let b: Box<MaybeUninit<T>> = Box::new(MaybeUninit::uninit());
            NonNull::new(Box::into_raw(b)).unwrap().cast()
        };
        Self::store(ptr.as_ptr(), v)
    }
}

fn main() {
    let mut words = vec![0u32; 4];
    let bytes = NonNull::slice_from_raw_parts(NonNull::new(words.as_mut_ptr()).unwrap(), 4);
    let mut b: RawBuf<u32> = RawBuf { ptr: NonNull::dangling(), cap: 0 };
    b.set(bytes, 4);
    unsafe {
        for i in 0..4 {
            b.ptr.as_ptr().add(i).write(i as u32 * 7);
        }
        println!("{} {}", *b.ptr.as_ptr().add(3), b.cap);
    }
    println!("{:?}", words);
    let p = Holder::uninit_ptr([5u16, 6, 7]);
    unsafe {
        println!("{:?}", *p);
        drop(Box::from_raw(p));
    }
    let z = Holder::uninit_ptr(());
    println!("{:?}", unsafe { *z });
}
