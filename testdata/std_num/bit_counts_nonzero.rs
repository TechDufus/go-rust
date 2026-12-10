// NonZero integer methods (leading/trailing zeros, count_ones, ilog2/10,
// is_power_of_two), a NonZero<T> annotated let inferring T through
// `NonZero::new(..).unwrap()`, and bit counts of negative signed and
// 128-bit values (no sign extension, both halves counted).
mod nonzero_methods {
    use std::num::{NonZeroU64, NonZeroI32, NonZero};

    pub fn run() {
        let a = NonZeroU64::new(0x80).unwrap();
        println!("{} {} {} {}", a.leading_zeros(), a.trailing_zeros(), a.count_ones(), a.is_power_of_two());
        println!("{} {}", a.ilog2(), NonZero::new(1000u32).unwrap().ilog10());
        let b = NonZeroI32::new(-1).unwrap();
        println!("{} {}", b.leading_zeros(), b.trailing_zeros());
        let c: NonZero<u8> = NonZero::new(6).unwrap();
        println!("{:?} {}", c.count_ones(), c.is_power_of_two());
    }
}

mod bit_counts {
    pub fn run() {
        let v: [i32; 4] = [-1, 1, i32::MIN, 0];
        for x in v {
            print!("{} {} {} {} {} | ", x.leading_zeros(), x.leading_ones(), x.trailing_ones(), x.count_ones(), x.count_zeros());
        }
        println!();
        let w: [i8; 3] = [-1, 1, -128];
        for x in w {
            print!("{} {} {} | ", x.leading_zeros(), x.leading_ones(), x.count_ones());
        }
        println!();
        let big: [u128; 4] = [0, 1, 1 << 100, u128::MAX];
        for x in big {
            print!("{} {} {} {} | ", x.leading_zeros(), x.trailing_zeros(), x.count_ones(), x.leading_ones());
        }
        println!();
        let s: i128 = -1 << 70;
        println!("{} {} {}", s.leading_ones(), s.trailing_zeros(), s.count_ones());
        println!("{} {}", (-1i64).leading_zeros(), (-2i16).leading_ones());
        println!("{} {}", 0u8.count_zeros(), 0xF0u8.trailing_ones());
    }
}

fn main() {
    nonzero_methods::run();
    bit_counts::run();
}
