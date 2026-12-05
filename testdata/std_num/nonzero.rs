use std::num::{NonZero, NonZeroU32, NonZeroUsize};
use std::mem::size_of;
fn main() {
    const FOO: NonZero<u64> = unsafe { NonZero::new_unchecked(2) };
    if let FOO = FOO { println!("matched {}", FOO); }
    let a = NonZeroU32::new(5).unwrap();
    println!("{} {:?} {:?}", a.get(), a, NonZeroU32::new(0));
    println!("{} {} {}", size_of::<Option<NonZeroU32>>(), size_of::<Option<NonZero<u8>>>(), size_of::<Option<NonZeroUsize>>());
    let p = std::thread::available_parallelism().unwrap();
    println!("{}", p.get() > 0);
}
