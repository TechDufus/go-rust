use std::mem::{align_of, size_of};
use std::num::NonZeroU32;

enum Empty {}
enum One {
    Only,
}
enum Three {
    A,
    B,
    C,
}
enum Big {
    X = 0,
    Y = 300,
}
enum Neg {
    A = -1,
    B = 1,
}
#[repr(u8)]
enum ReprU8 {
    A = 1,
    B = 2,
}
#[repr(u32)]
enum ReprU32 {
    A,
    B,
}
#[repr(C)]
enum ReprC {
    A,
    B,
}
enum Data {
    A(u32),
    B(u8),
}
enum Mixed {
    A(u8),
    B(u64),
    C,
}
enum Nested {
    A(Option<bool>),
    B,
    C,
}
enum PtrLike {
    Ref(&'static u32),
    Nothing,
}
enum Two {
    Left(Box<u8>),
    Right(Box<u8>),
}
#[repr(u8)]
enum ReprDataU8 {
    A(u32),
    B(u8),
}
#[repr(C)]
enum ReprDataC {
    A(u32),
    B(u8),
}

fn main() {
    println!("empty/one: {} {}", size_of::<Empty>(), size_of::<One>());
    println!("c-like: {} {} {}", size_of::<Three>(), size_of::<Big>(), size_of::<Neg>());
    println!("repr: {} {} {} {}", size_of::<ReprU8>(), size_of::<ReprU32>(), size_of::<ReprC>(), align_of::<ReprU32>());
    println!("data: {} {} {}", size_of::<Data>(), size_of::<Mixed>(), align_of::<Mixed>());
    println!("repr data: {} {}", size_of::<ReprDataU8>(), size_of::<ReprDataC>());
    println!("niche option: {} {} {} {}", size_of::<Option<&u8>>(), size_of::<Option<Box<u8>>>(), size_of::<Option<fn()>>(), size_of::<Option<NonZeroU32>>());
    println!("option scalars: {} {} {} {}", size_of::<Option<u8>>(), size_of::<Option<u32>>(), size_of::<Option<u64>>(), size_of::<Option<()>>());
    println!("option bool/char: {} {} {}", size_of::<Option<bool>>(), size_of::<Option<char>>(), size_of::<Option<Option<bool>>>());
    println!("option option ref: {} {}", size_of::<Option<Option<&u8>>>(), size_of::<Option<Option<char>>>());
    println!("nested: {} {}", size_of::<Nested>(), size_of::<PtrLike>());
    println!("two boxes: {}", size_of::<Two>());
    type R1 = Result<u32, u32>;
    type R2 = Result<(), Box<u8>>;
    type R3 = Result<u8, ()>;
    println!("result: {} {} {}", size_of::<R1>(), size_of::<R2>(), size_of::<R3>());
    println!("vec/string options: {} {}", size_of::<Option<String>>(), size_of::<Option<Option<String>>>());
    println!("ordering: {} {}", size_of::<std::cmp::Ordering>(), size_of::<Option<std::cmp::Ordering>>());
}
