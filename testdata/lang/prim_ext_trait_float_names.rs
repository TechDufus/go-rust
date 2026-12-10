// A user extension trait on i32 with float-only std names (regex-automata's
// I32::to_bits / from_bits zig-zag varints) applies: i32 has no inherent
// to_bits; f32/f64 keep theirs.
mod int {
    pub trait I32 {
        fn to_bits(self) -> u32;
        fn from_bits(n: u32) -> i32;
    }

    impl I32 for i32 {
        fn to_bits(self) -> u32 {
            self as u32
        }
        fn from_bits(n: u32) -> i32 {
            n as i32
        }
    }
}

use int::I32;

fn zig(n: i32) -> u32 {
    let mut un = n.to_bits() << 1;
    if n < 0 {
        un = !un;
    }
    un
}

fn zag(un: u32) -> i32 {
    let mut n = i32::from_bits(un >> 1);
    if un & 1 != 0 {
        n = !n;
    }
    n
}

fn main() {
    for n in [0, 1, -1, 2, -2, i32::MAX, i32::MIN] {
        print!("{}->{}->{} ", n, zig(n), zag(zig(n)));
    }
    println!();
    println!("{} {}", 1.5f32.to_bits(), f64::from_bits(4611686018427387904));
}
