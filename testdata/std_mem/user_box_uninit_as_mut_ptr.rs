// A user Box<MaybeUninit<T>> (allocator_api2's Box::new_in): `boxed.as_mut_ptr()`
// derefs to the MaybeUninit and takes its payload's address (the box's assoc
// fn `as_mut_ptr(b: &mut Self)` is not a method), and `*mut MaybeUninit<T>
// as *mut T` reads the payload.
use std::mem::MaybeUninit;
use std::ops::{Deref, DerefMut};

struct MyBox<T>(*mut T);

impl<T> MyBox<T> {
    fn new_uninit() -> MyBox<MaybeUninit<T>> {
        let b: Box<MaybeUninit<T>> = Box::new(MaybeUninit::uninit());
        MyBox(Box::into_raw(b))
    }
    // An associated fn, not a method: `boxed.as_mut_ptr()` must not pick it.
    #[allow(dead_code)]
    fn as_mut_ptr(b: &mut Self) -> *mut T {
        b.0
    }
    fn new(x: T) -> MyBox<T> {
        let mut boxed = Self::new_uninit();
        unsafe {
            boxed.as_mut_ptr().write(x);
            boxed.assume_init()
        }
    }
}

impl<T> MyBox<MaybeUninit<T>> {
    unsafe fn assume_init(self) -> MyBox<T> {
        MyBox(self.0 as *mut T)
    }
}

impl<T> Deref for MyBox<T> {
    type Target = T;
    fn deref(&self) -> &T {
        unsafe { &*self.0 }
    }
}

impl<T> DerefMut for MyBox<T> {
    fn deref_mut(&mut self) -> &mut T {
        unsafe { &mut *self.0 }
    }
}

fn main() {
    let b = MyBox::new([1, 2, 3]);
    println!("{:?} {}", *b, b.len());
    let s = MyBox::new(String::from("boxed"));
    println!("{}", *s);
}
