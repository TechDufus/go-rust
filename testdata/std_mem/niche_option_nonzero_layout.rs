// Option<NonZero<intN>> is the bare integer, None being zero.
use std::mem::size_of;
use std::num::{NonZeroU32, NonZeroU64, NonZeroU8, NonZeroUsize};

fn main() {
    println!("{} {} {} {}", size_of::<Option<NonZeroU8>>(), size_of::<Option<NonZeroU32>>(), size_of::<Option<NonZeroU64>>(), size_of::<Option<NonZeroUsize>>());
    let a = NonZeroU32::new(5);
    let b = NonZeroU32::new(0);
    println!("{:?} {:?} {}", a, b, a.map(|x| x.get() * 2).unwrap_or(0));
    let v: Vec<Option<NonZeroU8>> = (0..4u8).map(NonZeroU8::new).collect();
    println!("{:?}", v);
    let id: Option<NonZeroU64> = NonZeroU64::new(1 << 40);
    if let Some(i) = id {
        println!("{}", i);
    }
    println!("{}", a == NonZeroU32::new(5));
}
