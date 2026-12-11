// `<T as Add>::Output` and `<i32 as Add<T>>::Output` in return types resolve
// to the primitive operand type for the built-in operator impls.
use std::ops::{Add, BitXor, Neg, Shl};

fn add<T: Add>(a: T, b: T) -> <T as Add>::Output {
    a + b
}

fn add_i32<T>(x: T) -> <i32 as Add<T>>::Output
where
    i32: Add<T>,
{
    42i32 + x
}

fn neg<T: Neg>(x: T) -> T::Output {
    -x
}

fn mix<T: BitXor + Shl<u32>>(a: T, b: T) -> (<T as BitXor>::Output, <T as Shl<u32>>::Output)
where
    T: Copy,
{
    (a ^ b, a << 3)
}

fn main() {
    println!("{} {} {}", add(100f32, 200f32), add(3u8, 4u8), add_i32(0i32));
    println!("{} {}", neg(5i64), neg(2.5f64));
    println!("{:?} {:?}", mix(6u16, 3u16), add(true as u8, 1));
}
