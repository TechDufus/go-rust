// A generic type's static fn named without type arguments, its T inferred
// from a NonNull<T> argument (one past the end of an array included):
// `Self::CONST` and size_of::<T>() see T; an if whose branches give an
// unhinted `ptr::without_provenance_mut` and a typed pointer.
mod bucket_from_base {
    use std::ptr::{self, NonNull};

    struct Bucket<T> {
        ptr: NonNull<T>,
    }

    impl<T> Bucket<T> {
        const IS_ZERO_SIZED: bool = std::mem::size_of::<T>() == 0;

        unsafe fn from_base_index(base: NonNull<T>, index: usize) -> Self {
            let ptr = if Self::IS_ZERO_SIZED {
                ptr::without_provenance_mut(index + 1)
            } else {
                unsafe { base.as_ptr().sub(index) }
            };
            Self { ptr: unsafe { NonNull::new_unchecked(ptr) } }
        }

        fn addr(&self) -> usize {
            self.ptr.as_ptr() as usize
        }
    }

    pub fn run() {
        let mut data = [1u64, 2, 3, 4];
        let base = NonNull::new(unsafe { data.as_mut_ptr().add(4) }).unwrap();
        let b = unsafe { Bucket::from_base_index(base, 2) };
        println!("{}", unsafe { *b.ptr.as_ptr() });
        let z = unsafe { Bucket::<()>::from_base_index(NonNull::dangling(), 6) };
        println!("{}", z.addr());
        let q: *const u8 = if data.len() > 9 { ptr::null() } else { data.as_ptr() as *const u8 };
        println!("{}", q.is_null());
    }
}

mod assoc_const_sizes {
    use std::marker::PhantomData;

    struct B<T>(PhantomData<T>);

    impl<T> B<T> {
        const IS_ZST: bool = std::mem::size_of::<T>() == 0;
        const SIZE: usize = std::mem::size_of::<T>();

        fn check() -> (bool, usize) {
            (Self::IS_ZST, Self::SIZE)
        }
    }

    pub fn run() {
        println!("{:?} {:?}", B::<u64>::check(), B::<()>::check());
        println!("{} {}", B::<u32>::IS_ZST, B::<[u8; 3]>::SIZE);
    }
}

mod self_const_inferred {
    use std::ptr::NonNull;

    struct Bucket<T> {
        ptr: NonNull<T>,
    }

    impl<T> Bucket<T> {
        const IS_ZERO_SIZED: bool = std::mem::size_of::<T>() == 0;

        fn show(base: NonNull<T>) -> Self {
            println!("{} {}", std::mem::size_of::<T>(), Self::IS_ZERO_SIZED);
            Self { ptr: base }
        }
    }

    pub fn run() {
        let mut data = [1u64, 2];
        let base = NonNull::new(data.as_mut_ptr()).unwrap();
        let b = Bucket::show(base);
        println!("{}", unsafe { *b.ptr.as_ptr() });
    }
}

fn main() {
    bucket_from_base::run();
    assoc_const_sizes::run();
    self_const_inferred::run();
}
