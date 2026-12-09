// as_ptr / as_mut_ptr through ManuallyDrop<Vec<T>> are the Vec's buffer
// pointer (bytes' BytesMut::from_vec); through MaybeUninit<T> they point at
// the wrapped place itself.
use std::mem::{ManuallyDrop, MaybeUninit};

fn first(p: *mut u8) -> u8 {
    unsafe { *p }
}

fn main() {
    let mut v = ManuallyDrop::new(vec![7u8, 8, 9]);
    let p = v.as_mut_ptr();
    println!("{} {} {}", first(p), v.len(), v.capacity());
    let back = unsafe { Vec::from_raw_parts(p, v.len(), v.capacity()) };
    println!("{:?}", back);

    let m: MaybeUninit<[u16; 2]> = MaybeUninit::new([3, 4]);
    let q = m.as_ptr();
    println!("{:?}", unsafe { *q });
}
