macro_rules! bits {
    ($t:ty, $v:expr) => {{
        let x: $t = $v;
        println!(
            "{}: {:#x} ones={} zeros={} lz={} tz={} lo={} to={} rotl={:#x} rotr={:#x} swap={:#x} rev={:#x}",
            stringify!($t),
            x,
            x.count_ones(),
            x.count_zeros(),
            x.leading_zeros(),
            x.trailing_zeros(),
            x.leading_ones(),
            x.trailing_ones(),
            x.rotate_left(5),
            x.rotate_right(3),
            x.swap_bytes(),
            x.reverse_bits()
        );
        println!(
            "  be={:?} le={:?} to_be={:#x} to_le={:#x}",
            x.to_be_bytes(),
            x.to_le_bytes(),
            x.to_be(),
            x.to_le()
        );
        println!("  roundtrip {} {}", <$t>::from_be_bytes(x.to_be_bytes()) == x, <$t>::from_le_bytes(x.to_le_bytes()) == x);
        println!("  rot0 {} rotfull {} {}", x.rotate_left(0) == x, x.rotate_left(<$t>::BITS) == x, x.rotate_right(<$t>::BITS + 1) == x.rotate_right(1));
    }};
}

fn main() {
    bits!(u8, 0b1011_0001);
    bits!(i8, -3);
    bits!(u8, 0);
    bits!(u8, 255);
    bits!(u16, 0x1234);
    bits!(i16, -2);
    bits!(u32, 0xdeadbeef);
    bits!(i32, -123456789);
    bits!(u32, 1);
    bits!(u64, 0x0123456789abcdef);
    bits!(i64, i64::MIN);
    bits!(u64, 0);
    bits!(usize, 12345);
    bits!(isize, -1);
    bits!(u128, 0x0123456789abcdef_fedcba9876543210);
    bits!(i128, -2);
    bits!(u128, 1 << 100);
    bits!(u128, 0);
    bits!(i128, i128::MIN);

    println!("{:?}", u32::from_be_bytes([0x12, 0x34, 0x56, 0x78]));
    println!("{:?}", u32::from_le_bytes([0x12, 0x34, 0x56, 0x78]));
    println!("{:?}", i16::from_be_bytes([0xff, 0xfe]));
    println!("{:?}", u16::from_ne_bytes([1, 0]));
    println!("{:?}", 258u16.to_ne_bytes());
    println!("{:?}", i64::from_le_bytes([1, 2, 3, 4, 5, 6, 7, 0x80]));
    println!("{:?}", u128::from_be_bytes([1; 16]));
    println!("{:?}", 0x01020304u32.to_be_bytes().iter().map(|b| *b as u32).sum::<u32>());

    println!("{} {} {}", 0u8.leading_zeros(), 0u16.trailing_zeros(), 0u128.leading_zeros());
    println!("{} {}", u128::MAX.count_ones(), (u128::MAX >> 1).leading_zeros());
    println!("{} {}", 1u128.rotate_right(1), 1u128.rotate_left(127) == 1u128 << 127);
    println!("{} {}", (1u64 << 63).trailing_zeros(), (1i64 << 62).leading_zeros());
    println!("{}", (-1i32).count_ones());
    println!("{}", (-1i64).leading_ones());
    println!("{}", i8::MIN.trailing_zeros());
    println!("{:#010b} {:#o} {:x} {:X}", 5u8, 64, 255, 255u8);
    println!("{:b} {:b}", -1i8, -2i16);
    println!("{:x} {:x}", -1i32, i128::MIN);
    println!("{:08b}", 0b101u8.reverse_bits());
    println!("{}", 0xf0u8.reverse_bits());
    println!("{}", (0b1010u8 & 0b0110) | (1 << 7) ^ 0b11);
    println!("{} {}", !0u8, !0i32);
    println!("{} {}", 1u32 << 31, 1i32 << 30);
    println!("{} {}", -16i32 >> 2, 0xf0u8 >> 4);
    println!("{} {}", u64::MAX >> 63, i64::MIN >> 63);
    let mut flags = 0u32;
    flags |= 1 << 3;
    flags ^= 0b101;
    flags &= !1;
    println!("{:#b}", flags);
    let mut h: u64 = 0xcbf29ce484222325;
    for b in "hash me".bytes() {
        h ^= b as u64;
        h = h.wrapping_mul(0x100000001b3);
    }
    println!("{:016x}", h);
    let mut x: u32 = 12345;
    for _ in 0..5 {
        x ^= x << 13;
        x ^= x >> 17;
        x ^= x << 5;
    }
    println!("{}", x);
}
