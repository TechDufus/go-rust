use std::mem::{size_of, ManuallyDrop};

#[repr(C)]
union IntOrFloat {
    i: u32,
    f: f32,
}

#[derive(Clone, Copy)]
#[repr(C)]
union Bytes {
    word: u32,
    half: [u16; 2],
    raw: [u8; 4],
}

#[repr(C)]
union Mixed {
    small: u8,
    big: u64,
    pair: (u16, u16),
}

union Droppy {
    name: ManuallyDrop<String>,
    num: u64,
}

#[repr(C)]
union Generic<A: Copy, B: Copy> {
    a: A,
    b: B,
}

#[derive(Clone, Copy)]
#[repr(C)]
struct Point {
    x: u8,
    y: u8,
}

#[repr(C)]
union PointOrShort {
    p: Point,
    s: u16,
}

fn classify(u: IntOrFloat) -> &'static str {
    unsafe {
        match u {
            IntOrFloat { i: 0 } => "zero",
            IntOrFloat { i: 0x3f800000 } => "one",
            IntOrFloat { f } if f < 0.0 => "negative",
            _ => "other",
        }
    }
}

fn main() {
    let u = IntOrFloat { f: 1.0 };
    println!("{:#x}", unsafe { u.i });
    let mut u = IntOrFloat { i: 0x40000000 };
    println!("{}", unsafe { u.f });
    u.f = -2.5;
    println!("{:#x}", unsafe { u.i });
    println!("{} {} {}", classify(IntOrFloat { i: 0 }), classify(IntOrFloat { f: 1.0 }), classify(IntOrFloat { f: -3.0 }));

    let mut b = Bytes { word: 0x11223344 };
    unsafe {
        println!("{:x?} {:x?}", b.half, b.raw);
        b.raw[0] = 0xff;
        println!("{:#x}", b.word);
        b.half[1] = 0;
        println!("{:#x} {:?}", b.word, b.raw);
    }
    let copy = b;
    unsafe { println!("{:#x}", copy.word) };

    let m = Mixed { big: 0x0102030405060708 };
    unsafe {
        println!("{:#x} {:#x} {:x?}", m.small, m.big, m.pair);
    }
    // partial overwrite keeps the remaining bytes
    let mut m = Mixed { big: 0xffffffffffffffff };
    m.small = 0;
    println!("{:#x}", unsafe { m.big });

    let g: Generic<u32, [u8; 4]> = Generic { a: 0x01020304 };
    println!("{:?}", unsafe { g.b });
    let g2 = Generic::<u8, i8> { a: 200 };
    println!("{}", unsafe { g2.b });

    let pp = PointOrShort { p: Point { x: 1, y: 2 } };
    println!("{:#x}", unsafe { pp.s });
    let pp = PointOrShort { s: 0x0a0b };
    let p = unsafe { pp.p };
    println!("{} {}", p.x, p.y);

    let d = Droppy { name: ManuallyDrop::new(String::from("union")) };
    println!("{}", unsafe { &*d.name });
    let d2 = Droppy { num: 5 };
    println!("{}", unsafe { d2.num });

    println!("{} {} {}", size_of::<IntOrFloat>(), size_of::<Mixed>(), size_of::<Droppy>());
    type G1 = Generic<u8, u16>;
    type G2 = Generic<[u8; 5], u16>;
    println!("{} {}", size_of::<G1>(), size_of::<G2>());
}
