use std::mem::{align_of, size_of};

struct Reordered {
    a: u8,
    b: u32,
    c: u16,
}

#[repr(C)]
struct CLayout {
    a: u8,
    b: u32,
    c: u16,
}

#[repr(C, packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[repr(C, packed(2))]
struct Packed2 {
    a: u8,
    b: u32,
}

#[repr(align(16))]
struct Aligned(u8);

#[repr(transparent)]
struct Wrapper(u64);

struct Unit;

struct Generic<T> {
    flag: bool,
    value: T,
}

fn main() {
    println!("primitives: {} {} {} {} {} {} {}", size_of::<u8>(), size_of::<i16>(), size_of::<u32>(), size_of::<f64>(), size_of::<char>(), size_of::<bool>(), size_of::<usize>());
    println!("u128: {} {}", size_of::<u128>(), align_of::<u128>());
    println!("unit: {} {}", size_of::<()>(), size_of::<Unit>());
    println!("reordered: {} {}", size_of::<Reordered>(), align_of::<Reordered>());
    println!("repr(C): {} {}", size_of::<CLayout>(), align_of::<CLayout>());
    println!("packed: {} {}", size_of::<Packed>(), align_of::<Packed>());
    println!("packed(2): {} {}", size_of::<Packed2>(), align_of::<Packed2>());
    println!("aligned: {} {}", size_of::<Aligned>(), align_of::<Aligned>());
    println!("transparent: {} {}", size_of::<Wrapper>(), align_of::<Wrapper>());
    println!("tuples: {} {} {}", size_of::<(u8, u32)>(), size_of::<(u8, u16, u8)>(), size_of::<(u64, u8)>());
    println!("arrays: {} {} {}", size_of::<[u16; 5]>(), size_of::<[u8; 0]>(), align_of::<[u32; 3]>());
    println!("pointers: {} {} {} {}", size_of::<&u8>(), size_of::<*const u64>(), size_of::<Box<u32>>(), size_of::<fn(u8) -> u8>());
    println!("fat: {} {} {} {}", size_of::<&str>(), size_of::<&[u8]>(), size_of::<Box<dyn Fn()>>(), size_of::<*const [u8]>());
    println!("std: {} {} {}", size_of::<String>(), size_of::<Vec<u8>>(), size_of::<Option<Vec<u8>>>());
    println!("generic: {} {} {}", size_of::<Generic<u8>>(), size_of::<Generic<u32>>(), size_of::<Generic<u64>>());
    println!("nested: {}", size_of::<[(u8, u16); 3]>());
    println!("refcell/cell: {} {}", size_of::<std::cell::Cell<u32>>(), size_of::<std::cell::RefCell<u32>>());
}
