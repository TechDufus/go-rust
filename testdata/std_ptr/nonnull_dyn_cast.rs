// anyhow's raw-pointer shapes: Box::leak (the std API under test, as in
// anyhow's Own::new), NonNull::from(&mut T), new_unchecked unsizing a thin
// pointer to NonNull<dyn Trait>, cast_mut, and NonNull<str>::cast::<u8>().
use std::fmt::Display;
use std::ptr::{self, NonNull};

struct Holder<E> {
    tag: u8,
    obj: E,
}

struct Ref<T: ?Sized> {
    ptr: NonNull<T>,
}

impl<T: ?Sized> Ref<T> {
    fn from_raw(ptr: NonNull<T>) -> Self {
        Ref { ptr }
    }
    fn cast<U>(self) -> Ref<U> {
        Ref { ptr: self.ptr.cast::<U>() }
    }
    unsafe fn deref(&self) -> &T {
        unsafe { &*self.ptr.as_ptr() }
    }
}

unsafe fn object_ref<E: Display + 'static>(h: Ref<Holder<E>>) -> Ref<dyn Display> {
    let unerased: *const Holder<E> = h.ptr.as_ptr();
    Ref::from_raw(unsafe { NonNull::new_unchecked(ptr::addr_of!((*unerased).obj).cast_mut()) })
}

fn main() {
    let b = Box::new(Holder { tag: 7, obj: String::from("msg") });
    let raw: &'static mut Holder<String> = Box::leak(b);
    let tag = raw.tag;
    let r = Ref::from_raw(NonNull::from(raw));
    let d = unsafe { object_ref(r) };
    println!("{} {}", tag, unsafe { d.deref() });
    let s: Ref<str> = Ref::from_raw(NonNull::from("abc"));
    let p = s.cast::<u8>();
    println!("{}", unsafe { *p.deref() } as char);
}
