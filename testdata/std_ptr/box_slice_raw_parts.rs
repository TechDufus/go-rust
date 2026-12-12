// Box<[T]> through raw pointers (crossbeam-deque's Buffer): into_raw of a
// collected Box<[MaybeUninit<T>]> cast to *mut T, slice_from_raw_parts_mut
// back into Box::from_raw, and Box::leak of a boxed slice.
use std::mem::MaybeUninit;
use std::ptr;

struct Buffer<T> {
    ptr: *mut T,
    cap: usize,
}

impl<T> Buffer<T> {
    fn alloc(cap: usize) -> Buffer<T> {
        let ptr = Box::into_raw((0..cap).map(|_| MaybeUninit::<T>::uninit()).collect::<Box<[_]>>()).cast::<T>();
        Buffer { ptr, cap }
    }
    unsafe fn dealloc(self) {
        drop(Box::from_raw(ptr::slice_from_raw_parts_mut(self.ptr.cast::<MaybeUninit<T>>(), self.cap)));
    }
    unsafe fn write(&self, i: usize, v: T) {
        self.ptr.add(i).write(v)
    }
    unsafe fn read(&self, i: usize) -> T {
        self.ptr.add(i).read()
    }
}

fn main() {
    let b: Buffer<i32> = Buffer::alloc(4);
    unsafe {
        for i in 0..4 {
            b.write(i, (i * 10) as i32);
        }
        println!("{} {} {}", b.read(0), b.read(3), b.cap);
        b.dealloc();
    }
    let s: &'static mut [u8] = Box::leak(vec![1u8, 2, 3].into_boxed_slice());
    s[0] = 7;
    println!("{:?}", s);
}
