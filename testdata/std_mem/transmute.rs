use std::mem::{transmute, transmute_copy};

#[repr(C)]
#[derive(Debug, Clone, Copy, PartialEq)]
struct Rgba {
    r: u8,
    g: u8,
    b: u8,
    a: u8,
}

#[repr(transparent)]
#[derive(Debug, Clone, Copy)]
struct Meters(f32);

#[derive(Debug, Clone, Copy, PartialEq)]
#[repr(u8)]
enum Color {
    Red = 1,
    Green = 2,
    Blue = 4,
}

fn main() {
    // floats <-> bits
    let one: f32 = unsafe { transmute(0x3f800000u32) };
    let bits: u64 = unsafe { transmute(2.5f64) };
    println!("{} {:#x}", one, bits);
    println!("{}", unsafe { transmute::<u32, f32>(0x40490fdb) });
    println!("{:#x}", unsafe { transmute::<f32, u32>(-0.0) });

    // integers <-> byte arrays (little endian)
    let bytes: [u8; 4] = unsafe { transmute(0x01020304u32) };
    println!("{:?}", bytes);
    let n: u32 = unsafe { transmute([0x78u8, 0x56, 0x34, 0x12]) };
    println!("{:#x}", n);
    let halves: [u16; 2] = unsafe { transmute(0xAABBCCDDu32) };
    println!("{:x?}", halves);
    let wide: u64 = unsafe { transmute([1u32, 2u32]) };
    println!("{:#x}", wide);

    // signed/unsigned reinterpretation
    let neg: i32 = unsafe { transmute(0xFFFF_FFFEu32) };
    let big: u8 = unsafe { transmute(-1i8) };
    println!("{} {}", neg, big);

    // structs
    let px: Rgba = unsafe { transmute(0x04030201u32) };
    println!("{:?}", px);
    let packed: u32 = unsafe { transmute(Rgba { r: 0xAA, g: 0xBB, b: 0xCC, a: 0xDD }) };
    println!("{:#x}", packed);
    let m: Meters = unsafe { transmute(1.5f32) };
    let f: f32 = unsafe { transmute(m) };
    println!("{:?} {}", m, f);

    // enums with a fixed representation
    let c: Color = unsafe { transmute(4u8) };
    let tag: u8 = unsafe { transmute(Color::Green) };
    println!("{:?} {}", c, tag);

    // tuples and arrays of structs
    let pair: (u8, u8) = unsafe { transmute(0x0201u16) };
    println!("{:?}", pair);
    let back: u16 = unsafe { transmute((7u8, 9u8)) };
    println!("{:#x}", back);

    // bool/char
    let b: bool = unsafe { transmute(1u8) };
    let ch: char = unsafe { transmute(0x41u32) };
    println!("{} {}", b, ch);

    // references and pointers keep their identity
    let x = 42i32;
    let r: &i32 = &x;
    let p: *const i32 = unsafe { transmute(r) };
    println!("{}", unsafe { *p });
    let r2: &i32 = unsafe { transmute(p) };
    println!("{}", *r2);
    let f: fn(i32) -> i32 = |v| v * 2;
    let g: fn(i32) -> i32 = unsafe { transmute(f) };
    println!("{}", g(21));

    // &[u8] <-> &str
    let s: &str = unsafe { transmute::<&[u8], &str>(&[104u8, 105][..]) };
    println!("{}", s);
    let sl: &[u8] = unsafe { transmute("abc") };
    println!("{:?}", sl);

    // transmute_copy reads a prefix
    let word = 0x1122334455667788u64;
    let low: u32 = unsafe { transmute_copy(&word) };
    let first: u8 = unsafe { transmute_copy(&word) };
    println!("{:#x} {:#x}", low, first);

    // owning values survive a round trip
    let v = vec![1, 2, 3];
    let w: Vec<i32> = unsafe { transmute(v) };
    println!("{:?}", w);
    let o: Option<&i32> = unsafe { transmute(&x as *const i32) };
    println!("{:?}", o);
    let none: Option<&i32> = unsafe { transmute(0usize) };
    println!("{:?}", none);
}
