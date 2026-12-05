use std::convert::{TryFrom, TryInto};

fn main() {
    // From (infallible widening)
    println!("{} {} {}", i64::from(7i32), u64::from(200u8), i128::from(-5i64));
    println!("{} {} {}", u32::from('a'), u32::from(true), u8::from(false));
    println!("{} {}", i32::from(-3i8), u16::from(65u8));
    let wide: i64 = 5i32.into();
    let wider: u128 = u64::MAX.into();
    let f: f64 = 3i32.into();
    let g: f64 = 2.5f32.into();
    let ch: u32 = 'z'.into();
    println!("{} {} {} {} {}", wide, wider, f, g, ch);
    let c: char = 66u8.into();
    println!("{}", c);

    // TryFrom
    println!("{:?} {:?}", u8::try_from(255i32), u8::try_from(256i32));
    println!("{:?} {:?}", u8::try_from(-1i32), i8::try_from(-128i64));
    println!("{:?} {:?}", i8::try_from(128u8), u32::try_from(-1i64).is_err());
    println!("{:?} {:?}", u64::try_from(u128::MAX), u64::try_from(1u128 << 64));
    println!("{:?} {:?}", usize::try_from(5i8), isize::try_from(u64::MAX));
    println!("{:?} {:?}", i32::try_from(i64::MAX), i32::try_from(2147483647u64));
    println!("{:?} {:?}", u128::try_from(-1i128), i128::try_from(u128::MAX));
    let r: Result<u8, _> = 300u16.try_into();
    println!("{:?}", r);
    let r2: Result<i16, _> = 300u16.try_into();
    println!("{:?}", r2);
    let x: u8 = 200u32.try_into().unwrap();
    println!("{}", x);
    match u8::try_from(1000i32) {
        Ok(v) => println!("{}", v),
        Err(e) => println!("{} | {:?}", e, e),
    }
    let y: Result<u8, _> = u8::try_from(-5i32);
    println!("{}", y.is_err());
    println!("{:?} {:?}", char::try_from(65u32), char::try_from(0x110000u32).is_err());
    println!("{:?}", u8::try_from('a'));
    println!("{:?}", u8::try_from('é').is_err());

    // as casts between all widths
    println!("{} {} {}", -1i8 as u8, -1i8 as u16, -1i8 as u32);
    println!("{} {} {}", 255u8 as i8, 65535u16 as i16, 4294967295u32 as i32);
    println!("{} {} {}", 300i32 as u8, -300i32 as u8, 70000i32 as i16);
    println!("{} {}", u64::MAX as i64, i64::MIN as u64);
    println!("{} {}", i64::MAX as i32, i64::MIN as i32);
    println!("{} {}", u128::MAX as i8, (1u128 << 100) as u64);
    println!("{} {}", -1i128 as u128 == u128::MAX, i128::MAX as u128);
    println!("{} {} {}", 'A' as u8, '€' as u8, '€' as u32);
    println!("{} {}", 97u8 as char, 0x20ACu32 as u8 as char);
    println!("{} {}", true as u8 + true as u8, false as i64 - 1);
    println!("{} {}", usize::MAX as u32, isize::MIN as i16);
    println!("{} {}", 1u8 as usize, usize::MAX as u64 == u64::MAX);

    // arithmetic across inferred types
    let a = 200u8;
    let b = 100u8;
    println!("{}", a as u16 + b as u16);
    println!("{}", (a as i32 - b as i32 * 3));
    let idx: usize = 3;
    let off: i32 = -2;
    println!("{}", (idx as i32 + off) as usize);
    println!("{}", idx.wrapping_add(off as usize));
    println!("{:?}", idx.checked_add_signed(-4 as isize));
    println!("{}", (7u64 as f64 / 2.0) as u64);
    println!("{}", u32::MAX as f32);
    println!("{}", ((1u64 << 53) + 1) as f64);
    println!("{}", i32::MAX as f32 as i32);
    println!("{}", (0.1f32 + 0.2f32) as f64);

    // size / parsing round trips
    let n: i32 = -17;
    let s = n.to_string();
    println!("{} {} {}", s, s.len(), s.parse::<i32>().unwrap() == n);
    println!("{}", format!("{:>5}|{:<5}|{:^5}|{:05}|{:+}", 42, 42, 42, 42, 42));
    println!("{}", format!("{:#x}|{:#X}|{:#b}|{:#o}|{:08.3}", 255, 255, 5, 8, 3.14159));
    println!("{}", format!("{:e} {:E} {:e}", 1500.0, 0.00025, 7u32));
    println!("{}", format!("{:10.3e}|{:<12e}|", 123456.0, 0.5));
    println!("{:?} {:?}", 42u8, -42i128);
    println!("{:5}|{:<5}|{:^5}|", 'x', 'y', 'z');
    println!("{:>width$} {:.prec$} {:>w2$.p2$}", 7, 1.23456, 9.87654, width = 4, prec = 2, w2 = 8, p2 = 3);
    let width = 6;
    println!("[{:width$}] [{:<width$}] [{:^width$.1}]", 1, 2, 3.14159);
    println!("{}", u8::MAX.to_string() + &i8::MIN.to_string());
    println!("{}", (1u64 << 40).to_string().len());

    // bool methods
    println!("{:?} {:?}", true.then(|| 5), false.then(|| 5));
    println!("{:?} {:?}", true.then_some("yes"), false.then_some("yes"));
    let evens: Vec<i32> = vec![1, 2, 3, 4, 5, 6, 7, 8, 9].into_iter().filter_map(|x| (x % 2 == 0).then_some(x * x)).collect();
    println!("{:?}", evens);
    let t = (3 > 2).then(|| "big").unwrap_or("small");
    println!("{}", t);
    println!("{} {}", true & false, true ^ true);
    println!("{} {}", true as i32 + 1, !false);
    println!("{:?} {:?}", "true".parse::<bool>(), bool::from_str_helper());
}

trait Helper {
    fn from_str_helper() -> Option<bool>;
}
impl Helper for bool {
    fn from_str_helper() -> Option<bool> {
        "false".parse().ok()
    }
}
