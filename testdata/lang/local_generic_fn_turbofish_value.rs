// A block-local generic fn used as a value with a turbofish naming the
// enclosing fn's parameter (`call::<F>`, crossbeam-epoch Deferred::new), and
// two sibling blocks each declaring their own `call`.
use std::mem::MaybeUninit;
use std::ptr;

struct Deferred {
    call: unsafe fn(*mut u8),
    data: MaybeUninit<[usize; 3]>,
}

impl Deferred {
    fn new<F: FnOnce()>(f: F) -> Self {
        unsafe {
            if std::mem::size_of::<F>() <= std::mem::size_of::<[usize; 3]>() {
                let mut data = MaybeUninit::<[usize; 3]>::uninit();
                ptr::write(data.as_mut_ptr().cast::<F>(), f);
                unsafe fn call<F: FnOnce()>(raw: *mut u8) {
                    let f: F = ptr::read(raw.cast::<F>());
                    f();
                }
                Deferred { call: call::<F>, data }
            } else {
                let b: Box<F> = Box::new(f);
                let mut data = MaybeUninit::<[usize; 3]>::uninit();
                ptr::write(data.as_mut_ptr().cast::<Box<F>>(), b);
                unsafe fn call<F: FnOnce()>(raw: *mut u8) {
                    let b: Box<F> = ptr::read(raw.cast::<Box<F>>());
                    (*b)();
                }
                Deferred { call: call::<F>, data }
            }
        }
    }

    fn call(mut self) {
        let call = self.call;
        unsafe { call(self.data.as_mut_ptr().cast::<u8>()) };
    }
}

fn main() {
    let n = 41u64;
    Deferred::new(move || println!("small {}", n + 1)).call();
    let big = [7u64; 8];
    Deferred::new(move || println!("big {}", big.iter().sum::<u64>())).call();
    let s = String::from("owned");
    Deferred::new(move || println!("{}", s)).call();
}
